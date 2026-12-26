<p align="center">
  <img src="web/public/favicon.svg" width="96" alt="Dbollo logo" />
</p>

<h1 align="center">Dbollo · 大菠萝配置中心</h1>

<p align="center">
  <b>一个二进制、零外部依赖、毫秒级推送的分布式配置中心</b><br/>
  沿用 Apollo 的“应用 / 环境 / 集群 / 命名空间”模型，部署更轻、推送更快、改生产更安心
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
  <a href="README.md">English</a> ·
  <b>简体中文</b> ·
  <a href="README.ja.md">日本語</a> ·
  <a href="README.ko.md">한국어</a>
</p>

<p align="center">
  <a href="#快速开始">快速开始</a> ·
  <a href="#功能特性">功能特性</a> ·
  <a href="#安装部署">安装部署</a> ·
  <a href="#客户端接入">客户端接入</a> ·
  <a href="#与-apollo-对比">与 Apollo 对比</a> ·
  <a href="docs/SSO.md">单点登录</a> ·
  <a href="docs/DESIGN.md">设计说明</a>
</p>

---

Dbollo（大菠萝）是一个面向微服务的配置中心。它保留了 [Apollo](https://github.com/apolloconfig/apollo) 被广泛认可的四级模型和“草稿 → 发布”语义，同时针对 Apollo 部署组件多、推送靠扫库、灰度和发布校验能力弱等问题重新设计：

- 🍍 **部署只要一个文件**：Go 编写，内嵌 SQLite 与 Web 控制台，一个进程管理所有环境。不需要 JVM、Eureka，默认也不需要 MySQL。
- ⚡ **推送毫秒级送达**：发布事件在进程内直接推给订阅者（SSE），不扫库。2000 个连接同时订阅时，全部收到推送的 p99 约 22 ms。
- 🛡️ **改生产更安心**：JSON Schema 发布前校验、按比例 / IP / 标签灰度、双人审批、发布窗口与变更冻结、任意版本回滚、敏感配置加密。
- 🧩 **需要时再上高可用**：同一个二进制接上 MySQL 或 PostgreSQL 即可多副本部署，副本之间不直接通信，不需要注册中心或消息队列。

![控制台概览](docs/screenshots/02-dashboard.png)

## 目录

- [为什么做 Dbollo](#为什么做-dbollo)
- [功能特性](#功能特性)
- [架构](#架构)
- [快速开始](#快速开始)
- [安装部署](#安装部署)
- [界面预览](#界面预览)
- [核心概念](#核心概念)
- [客户端接入](#客户端接入)
- [配置参数](#配置参数)
- [运维](#运维)
- [性能](#性能)
- [与 Apollo 对比](#与-apollo-对比)
- [从 Apollo 迁移](#从-apollo-迁移)
- [测试与质量](#测试与质量)
- [项目结构](#项目结构)
- [常见问题](#常见问题)
- [项目状态与路线图](#项目状态与路线图)
- [参与贡献](#参与贡献)
- [安全](#安全)
- [许可证与致谢](#许可证与致谢)
- [Star History](#star-history)

## 为什么做 Dbollo

Apollo 是国内使用最广的配置中心之一，模型设计得很好，但在实际运维中常遇到这些问题（详细分析见[设计说明](docs/DESIGN.md#1-apollo-分析)）：

| 痛点 | Apollo 现状 | Dbollo 的做法 |
| --- | --- | --- |
| 部署重 | Config Service、Admin Service、Meta Server、Eureka、Portal，每个环境一套服务和数据库；四个环境至少 5 个库 | 一个二进制管理全部环境，默认内嵌 SQLite |
| 推送有延迟 | `ReleaseMessageScanner` 默认每秒扫一次库，延迟下限在秒级 | 进程内事件直接唤醒订阅者，单机毫秒级；多副本经数据库事件表转发，约 30 ms |
| 发布缺少护栏 | 只校验格式能否解析 | JSON Schema 校验类型、范围、必填项；不合规发布不出去 |
| 灰度粒度粗 | IP、标签、AppId 精确匹配 | 按比例稳定分桶 + IP / 网段 + 实例标签 |
| 敏感配置 | 明文存储、明文展示 | AES-256-GCM 加密落库、界面打码、查看留痕、凭令牌读取 |
| 发布节奏管控 | 没有定时发布、发布窗口、变更冻结 | 三者都有，另有留痕的紧急发布 |

## 功能特性

**发布安全**

- **草稿与差异**：随时改草稿不影响线上，发布前查看与线上版本的差异
- **发布前校验**：每个命名空间可配置 JSON Schema，类型、范围、必填项不对就发布不出去
- **灰度发布**：按实例比例（稳定分桶）、IP / 网段、实例标签灰度；支持一键全量和撤销；灰度期间也能全量发布，可选结束或保留灰度
- **指标门禁与自动放量**：灰度期间按 Prometheus 指标或 Alertmanager 告警判定，变坏自动撤销；可按 1% → 10% → 50% → 100% 自动放量，每步观察通过才继续；监控断了只暂停、不误回滚（[说明](docs/GATES.md)）
- **双人审批**：开启后发布变成申请单，不能自批，草稿再改动则申请自动过期
- **任意版本回滚**：回滚生成新版本而不改写历史，任意两个版本可对比
- **发布管控**：定时发布、按环境的发布窗口（支持跨天和时区）、应用级 / 全局变更冻结，窗口外或冻结中可填写原因紧急发布，全程留痕

**配置模型**

- **多格式命名空间**：properties、JSON、YAML、纯文本，表格编辑与文本编辑随时切换
- **AI 配置**：`prompt` 命名空间管理 Prompt 模板，用到未声明的变量发不出去；`model-route` 管理模型、参数和降级模型，参数越界发不出去（[说明](docs/AI-CONFIG.md)）
- **公共命名空间**：一个应用公开，其他应用关联后自动继承，并可按应用 / 环境 / 集群覆盖；JSON / YAML 深度合并，合并结果再过公共 Schema
- **集群回退**：集群没有发布的命名空间自动使用 default 集群的配置
- **环境对比与同步**：两个环境或集群逐 key 对比，勾选后同步到目标环境的草稿
- **全局搜索**：跨应用、跨环境搜索 key 和 value

**实时推送与客户端**

- **SSE 推送**：毫秒级送达，同时兼容 Apollo 风格的长轮询；ETag 缓存，未变化返回 304
- **四种官方 SDK**：Go、Java（含 Spring Boot Starter）、Python（同步 + asyncio）、Node.js（TypeScript），全部零第三方运行时依赖
- **本地缓存兜底**：服务端不可用时应用照常从缓存启动，恢复后自动重连；各 SDK 缓存文件格式互通
- **Spring Boot 热更新**：`@Value` 与 `@ConfigurationProperties` 发布后自动更新，支持 Spring Boot 3 / 4

**安全与审计**

- **敏感配置加密**：AES-256-GCM，界面打码，查看留痕；信封加密，数据密钥带版本、可在线轮换，主密钥可放在 HashiCorp Vault 或 AWS KMS，并可加一把离线恢复密钥（[密钥管理](docs/KEYS.md)）
- **按环境的权限**：管理员 + 每个应用的负责人 / 编辑者 / 只读者，负责人可以按环境单独调整。PRO 这类受保护环境里，编辑者默认只读，负责人单独授权后才能修改和发布
- **账号管理**：管理员可以停用、删除、解锁账号和重置密码；密码连续输错会临时锁定；没有默认密码，第一个管理员拿到的是一次性密码
- **访问令牌**：分客户端、Open API 只读、Open API 读写三种，可限定到一个环境，搜索、变更历史和审批申请里也只看得到这个环境
- **单点登录**：OIDC / OAuth 2.0、CAS、LDAP / Active Directory，首次登录自动建号，组映射到管理员和应用角色，账号密码登录可以只留给管理员作应急入口（[配置说明](docs/SSO.md)）
- **客户端鉴权**：新应用默认要求客户端携带令牌；老应用可先切到观察模式，控制台标出还没带令牌的实例，再一键改成强制（[客户端鉴权指南](docs/CLIENT-AUTH.md)）
- **审计日志**：所有写操作留痕
- **可靠 Webhook**：HMAC-SHA256 签名，与变更同一事务落库，失败自动重试 7 次，控制台可看投递记录并手动重试

**运维与高可用**

- **单机零配置**：默认 SQLite，一个进程即可
- **多副本高可用**：接 MySQL 8 或 PostgreSQL 13+，多副本放在负载均衡后面；主节点租约负责定时发布和清理，崩溃后自动接管
- **可观测**：`/metrics` 提供 Prometheus 指标，`/livez`、`/readyz` 探针，控制台显示在线实例和所用版本
- **导出导入**：按应用 / 环境把配置导出成文件，导入到同一套或另一套实例，用于误删恢复、搬迁集群和灾备；敏感值默认不导出，可用口令加密导出，导入可预演、按审批与冻结规则发布（[导出导入](docs/BACKUP.md)）
- **部署示例**：Docker、docker-compose 三副本、Kubernetes 清单

## 架构

```mermaid
flowchart LR
  subgraph Clients[业务应用]
    SDK[Go / Java / Python / Node.js SDK<br/>SSE + 本地缓存]
    HTTP[任意语言<br/>HTTP 拉取 / 长轮询]
    CI[CI / 脚本<br/>Open API]
  end
  subgraph Dbollo[dbollo 进程]
    UI[Web 控制台<br/>React，内嵌在二进制里]
    API[管理 API / Open API<br/>/api/*]
    CAPI[客户端 API<br/>/v1/*]
    Core[领域服务<br/>发布 / 灰度 / 审批 / 管控 / 权限]
    Hub[推送中心<br/>进程内发布订阅]
  end
  DB[(SQLite 默认<br/>或 MySQL / PostgreSQL)]
  WH[Webhook 接收方]
  Prom[Prometheus]

  UI --> API --> Core
  CI --> API
  SDK --> CAPI
  HTTP --> CAPI
  CAPI --> Core --> DB
  Core -- 发布事件 --> Hub -- SSE / 长轮询唤醒 --> CAPI
  Core -- 落库投递 + HMAC 签名 --> WH
  Prom --> CAPI
```

多副本部署时，所有副本运行同一个二进制、连同一个数据库、用同一个主密钥：

```mermaid
flowchart LR
  C[业务应用 SDK] --> LB[负载均衡<br/>Nginx / Ingress]
  LB --> N1[dbollo 副本 1]
  LB --> N2[dbollo 副本 2]
  LB --> N3[dbollo 副本 3]
  N1 & N2 & N3 --> DB[(MySQL / PostgreSQL)]
```

发布的副本把事件写入数据库事件表，其他副本每 100 ms 读取一次并唤醒自己的订阅者；定时发布和清理由主节点（数据库租约选出）执行。详见[设计说明 · 高可用](docs/DESIGN.md#11-高可用)。

## 快速开始

需要 Go 1.26+ 和 Node.js 20+：

```bash
git clone https://github.com/Chenfyuan/dbollo.git
cd dbollo
make build              # 构建前端并编译出 bin/dbollo
./bin/dbollo -demo      # 带演示数据启动
```

浏览器打开 <http://localhost:8080>，用 `admin` / `admin123` 登录。

`-demo` 会在空库中导入三个示例应用（订单服务、支付网关、商品搜索），包含发布历史、进行中的灰度、待审批申请、公共命名空间 `common.redis`、发布窗口、冻结和一个定时发布。演示账号 `lihua`、`wangfang` 的密码都是 `demo1234`。

然后在另一个终端订阅配置，再到控制台改一个值并发布，就能看到推送：

```bash
curl -N "http://localhost:8080/v1/watch?app=order-service&env=PRO&ns=application:0"
```

演示里的订单服务处于客户端鉴权的**观察模式**，所以上面不带令牌也能订阅，响应头里会有 `X-Dbollo-Auth-Warning` 提示；自己新建的应用默认要求令牌，见[客户端鉴权指南](docs/CLIENT-AUTH.md)。

## 安装部署

### 发行包

```bash
make dist        # 交叉编译 linux/amd64、linux/arm64、darwin/amd64、darwin/arm64、windows/amd64 到 dist/
```

解压后直接运行 `./dbollo`。现成的压缩包附在每个 [GitHub Release](https://github.com/Chenfyuan/dbollo/releases) 上。每次推送到 `main`，Release 工作流也会打一份包，可以在那次运行的 Artifacts 里下载。

### Docker

从 1.2.0 起，每个版本都会把 linux/amd64 和 linux/arm64 镜像发布到 GitHub 容器镜像仓库，以非 root 用户运行，大小约 38 MB：

```bash
docker run -d --name dbollo -p 8080:8080 -v dbollo-data:/data \
  -e DBOLLO_ADMIN_PASSWORD='请换成强密码' ghcr.io/chenfyuan/dbollo:1.4.0
```

标签有 `1.4.0`（精确版本）、`1.4`（该次版本的最新补丁）和 `latest`。想自己构建，用仓库里的多阶段 [Dockerfile](Dockerfile)：`docker build -t dbollo .`

### Docker Compose 三副本

[deploy/compose](deploy/compose/docker-compose.yml) 是 PostgreSQL + 3 个副本 + Nginx 的完整示例：

```bash
cd deploy/compose
export DBOLLO_MASTER_KEY=$(openssl rand -hex 32)   # 务必保存好，敏感配置用它加密
docker compose up -d --build
docker compose logs dbollo-1 dbollo-2 dbollo-3 | grep -A3 one-time   # admin 的一次性密码
# 打开 http://localhost:8080 ，用 admin 登录后设置自己的密码
```

换成 MySQL 8.0.13+ 时，替换 `db` 服务并把 `DBOLLO_DB` 改成 `mysql://dbollo:dbollo@db:3306/dbollo`。

### Kubernetes

[deploy/kubernetes/dbollo.yaml](deploy/kubernetes/dbollo.yaml) 包含 3 副本 Deployment、Service、PodDisruptionBudget 和 Ingress（已关闭代理缓冲，适配 SSE）。数据库使用你已有的 MySQL 或 PostgreSQL：

```bash
kubectl create namespace dbollo
kubectl -n dbollo create secret generic dbollo \
  --from-literal=master-key=$(openssl rand -hex 32) \
  --from-literal=db='postgres://dbollo:密码@postgres.example:5432/dbollo?sslmode=require' \
  --from-literal=admin-password='请换成强密码'   # 可选，不设时一次性密码会打印在某个 Pod 的日志里
# 清单默认用 ghcr.io/chenfyuan/dbollo；集群访问不了 ghcr.io 时，把 image 改成你自己的镜像仓库
kubectl -n dbollo apply -f deploy/kubernetes/dbollo.yaml
```

> 这份清单在单节点 k3s（Kubernetes 1.34）上原样部署并实测过：删除 Pod、强杀进程、副本卡死和滚动更新时，客户端都能自动切到其他副本，配置最终一致，结果见[部署实测报告](docs/DEPLOY-TEST.md)。多节点、Ingress 和云负载均衡还没测，使用前请按自己的集群检查一遍。

### 手动部署多副本

所有副本使用同一个 `DBOLLO_DB` 和同一个 `DBOLLO_MASTER_KEY`，放在负载均衡后面即可：

```bash
export DBOLLO_DB='postgres://dbollo:密码@db.internal:5432/dbollo'   # 或 mysql://dbollo:密码@db.internal:3306/dbollo
export DBOLLO_MASTER_KEY=$(openssl rand -hex 32)                      # 所有副本必须相同
./bin/dbollo -node-id dbollo-1                                         # 每台机器各起一个
```

管理员可以通过 `GET /api/cluster` 查看各副本状态和当前主节点。

### 上线检查清单

- [ ] 设置 `DBOLLO_ADMIN_PASSWORD`，或用首次启动日志里的一次性密码登录后设置自己的密码
- [ ] 把生产环境标记为受保护环境，只给真正改生产的人授权编辑
- [ ] 接入单点登录时，在[登录配置](docs/SSO.md)里设置 `publicUrl`（用 OIDC、OAuth2、CAS 时必填）和 `passwordLogin: admins`，保留 `admin` 作应急入口
- [ ] 备份主密钥（`master.key` 文件或 `DBOLLO_MASTER_KEY`），或用 `-kms` 放到 Vault / AWS KMS；再用 `-recovery-public-key` 加一把离线恢复密钥。主密钥和恢复密钥都没有时，已加密的敏感配置无法解密（[密钥管理](docs/KEYS.md)）
- [ ] 反向代理对 `/v1/watch` 关闭缓冲（Nginx：`proxy_buffering off;`），读超时大于服务端 20 秒心跳
- [ ] 受保护环境（如 PRO）开启发布审批，按需设置发布窗口
- [ ] 所有应用都改成强制客户端鉴权（控制台首页会列出还没改的），然后设 `DBOLLO_CLIENT_AUTH_MIN=enforce`，见[客户端鉴权指南](docs/CLIENT-AUTH.md)
- [ ] Prometheus 抓取 `/metrics`，负载均衡用 `/readyz` 做健康检查（Kubernetes 存活探针用 `/livez`），并对 `dbollo_db_up` 告警
- [ ] 需要高可用时使用 MySQL / PostgreSQL，并为数据库本身配置主从或托管服务

### 前端开发

```bash
./bin/dbollo -demo                 # 后端跑在 8080
cd web && npm ci && npm run dev    # Vite 开发服务器，自动代理 /api、/v1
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

| 发布管控（变更冻结、定时发布） | 深色主题 |
| --- | --- |
| ![发布管控](docs/screenshots/13-release-controls.png) | ![深色主题](docs/screenshots/03-namespace-items-dark.png) |

| 用户与账号状态 | 按环境授权 |
| --- | --- |
| ![用户与账号状态](docs/screenshots/17-users.png) | ![按环境授权](docs/screenshots/18-env-permissions.png) |

更多截图在 [docs/screenshots](docs/screenshots)，包括公共命名空间、应用设置、账号设置和 Webhook 投递记录。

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

一次典型的变更流程：**修改草稿 → 查看差异 → 发布（可选灰度、可选定时）→ 观察 → 全量或回滚**。开启“发布需审批”的命名空间，发布这一步变成“提交申请 → 另一位负责人批准”。设置了发布窗口或变更冻结的环境，窗口外和冻结期间不能发布（含回滚、灰度转全量），负责人可以填写原因紧急发布。

### 用户与权限

| 谁 | 能做什么 |
| --- | --- |
| 管理员 | 所有应用的所有操作，管理用户和环境 |
| 应用负责人 | 应用内所有环境的所有操作：成员、命名空间、令牌、审批、发布管控 |
| 应用编辑者 | 在非受保护环境里修改草稿和发布 |
| 应用只读者 | 查看配置和历史，敏感值保持打码 |

**受保护环境**（默认是 PRO）里，应用编辑者只能查看。负责人在“应用设置 → 成员与权限”里点“调整”，可以单独授权某人在这个环境可编辑。这种环境授权在该环境里替代应用角色，两个方向都可以：也能让编辑者在 UAT 只读，或让只读者在 DEV 可编辑。管理员在“用户与环境”里设置哪些环境受保护。

账号：

- **首次启动**：没有设置 `DBOLLO_ADMIN_PASSWORD` 时，`admin` 的一次性密码会打印在服务日志里，首次登录必须改成自己的密码。只有 `-demo` 还用 `admin123`。
- **停用**：对方立即在所有地方退出登录，也不能再登录；成员关系保留，重新启用即可恢复。
- **删除**：对方立即退出登录并移出所有应用。审计日志、发布和审批记录里仍显示这个名字，用户名也不能再分配给别人。如果对方是某个应用唯一的负责人，需要先交接。
- **重置密码**：管理员可以自己设置或自动生成（只显示一次），可要求下次登录时修改；同时解除锁定并结束对方所有登录。
- **登录锁定**：连续输错 5 次密码锁定 15 分钟（`DBOLLO_LOGIN_MAX_FAILURES`、`DBOLLO_LOGIN_LOCK_MINUTES`），管理员可以提前解锁。每个副本还会限制同一个地址对多个账号反复试密码。
- **最后一个管理员的密码丢了**：在能连到数据库的机器上运行 `dbollo reset-password -user admin`（带上服务端的 `-data` 或 `-db`），会打印一次性密码，并启用、解锁这个账号。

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
| 定时发布 | 发布时选择执行时间（10 秒后到 90 天内），到点发布的就是当时确认的那份改动，之后再改草稿不影响它；到点前有人发布过则自动作废，不会覆盖别人的改动。需审批的命名空间，批准后按申请里的时间发布 |
| 发布窗口 | 负责人按环境设置每周哪几天、几点到几点可以发布，支持跨天窗口（如周五 22:00 到周六 02:00）和时区（默认 `Asia/Shanghai`，可用 `DBOLLO_TZ` 修改） |
| 变更冻结 | 负责人可对自己的应用设置冻结（可限定环境），管理员可设置全局冻结；冻结期间定时发布到点也不会执行 |
| 紧急发布 | 窗口外或应用冻结中，负责人填写原因后可以发布；全局冻结只有管理员可以紧急发布。原因写进发布说明和审计日志 |
| 灰度期间全量 | 灰度进行中再全量发布或回滚时，选择“结束灰度”（所有实例拿到新内容）或“保留灰度”（灰度实例继续用灰度版本） |

控制台左侧“发布管控”页汇总所有冻结和定时发布；发布窗口在“应用设置 → 发布管控”里设置。

## 客户端接入

| SDK | 运行环境 | 安装 | 亮点 | 文档 |
| --- | --- | --- | --- | --- |
| Go | Go 1.26+ | `go get` | 变更回调、本地缓存、可调重连上限 | 见下文 |
| Java | Java 17+ | Maven Central：`io.github.chenfyuan.dbollo:dbollo-client` | 零依赖；SSE 不通时自动改用长轮询 | [sdk/java](sdk/java/README.md) |
| Spring Boot | Spring Boot 3 / 4 | Maven Central：`io.github.chenfyuan.dbollo:dbollo-spring-boot-starter` | `@Value`、`@ConfigurationProperties` 热更新 | [sdk/java](sdk/java/README.md#spring-boot) |
| Python | Python 3.10+ | `pip install dbollo` | 同步 + asyncio，YAML / JSON 展开 | [sdk/python](sdk/python/README.md) |
| Node.js | Node.js 20+ | `npm install dbollo` | TypeScript，ESM + CommonJS，`for await` | [sdk/node](sdk/node/README.md) |

所有 SDK 都支持 SSE 实时推送、变更回调、灰度标签、访问令牌和本地缓存兜底。

**新建的应用默认要求客户端携带令牌**：在控制台「应用设置 → 访问令牌」创建权限为“客户端读取配置”的令牌，通过环境变量 `DBOLLO_TOKEN` 交给 SDK（下面的示例都这样写）。没带令牌的请求会收到 401；老应用的设置升级后不变。三种模式、各 SDK 的配置方式和老应用的切换步骤见[客户端鉴权指南](docs/CLIENT-AUTH.md)。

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
    Token:      os.Getenv("DBOLLO_TOKEN"), // 读取敏感配置、或应用开启了客户端鉴权时需要
    Labels:     []string{"canary"},         // 参与标签灰度，可选
    CacheDir:   "/var/cache/dbollo",        // 本地缓存，服务端不可用时兜底
    MaxBackoff: 30 * time.Second,           // 断线重连的最长等待，默认 30 秒；连上后清零
    IdleTimeout: 70 * time.Second,          // 事件流静默多久后重连，默认 70 秒（服务端每 20 秒发心跳），防止挂在卡死的副本上
    RefreshInterval: 5 * time.Minute,       // 定时兜底拉取，默认 5 分钟，负数关闭；万一漏收通知也能追上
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

### Java

纯 Java 客户端零第三方依赖。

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

`@Value("${payment.timeout}")` 字段与 setter、JavaBean 风格的 `@ConfigurationProperties` 在发布后自动更新，并发布 `DbolloConfigChangedEvent` 供业务监听。构造器注入的值只在启动时注入，不会热更新。

### Python

零第三方依赖（PyYAML 可选），同时提供同步和 asyncio 客户端。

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

### Node.js

TypeScript 编写，零运行时依赖（使用内置 `fetch`），同时提供 ESM 和 CommonJS。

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
AUTH="Authorization: Bearer $DBOLLO_TOKEN"   # 应用的 client 令牌

# 拉取配置（JSON），支持 If-None-Match
curl -s -H "$AUTH" http://localhost:8080/v1/configs/order-service/PRO/default/application

# 拉取原文：properties / json / yaml / text
curl -s -H "$AUTH" http://localhost:8080/v1/configs/order-service/PRO/default/application/raw

# 订阅变更（SSE，推荐）。ns 格式为 名称:已知版本ID，多个用逗号分隔
curl -N -H "$AUTH" "http://localhost:8080/v1/watch?app=order-service&env=PRO&ns=application:0"

# 订阅变更（长轮询）
curl -s -H "$AUTH" "http://localhost:8080/v1/notifications?app=order-service&env=PRO&ns=application:0&timeout=60"
```

客户端可通过查询参数 `instance`（实例 ID）、`ip`、`labels` 参与灰度，用 `tag` 跟随某个版本标签（见[版本标签](docs/AI-CONFIG.md#版本标签)）；令牌放在 `Authorization: Bearer dbk_...` 或 `?token=` 中。应用要求令牌而请求没带（或带错）时返回 401；应用处于观察模式时照常返回，但响应头带 `X-Dbollo-Auth-Warning`。

关联了公共命名空间时，返回的 `configurations` 已经是合并后的结果，`releaseId` 是由公共版本和本应用版本算出的组合 ID（任一方发布都会变化），另外多一个 `layers` 字段列出两层各自的版本。只比较 `releaseId` 是否变化的客户端无需改动。

### Open API（CI / 脚本）

在“应用设置 → 访问令牌”创建权限为“Open API 读写与发布”的令牌：

```bash
TOKEN=dbk_xxx
BASE=http://localhost:8080/api/apps/order-service/envs/FAT/clusters/default/namespaces/application

curl -X PUT  -H "Authorization: Bearer $TOKEN" -d '{"value":"200"}' $BASE/items/pool.size
curl -X POST -H "Authorization: Bearer $TOKEN" -d '{"title":"CI 自动发布"}' $BASE/publish
```

完整接口列表见[设计说明 · 接口一览](docs/DESIGN.md#9-接口一览)。

### Webhook

发布、灰度、回滚后，Dbollo 向配置的地址 POST 一条 JSON。定时发布到点没有执行时（被冻结或窗口拦下、内容已过期）会发送 `release.schedule-failed` / `release.schedule-stale`。指标门禁和自动放量另有 `release.gate-fail`、`release.rollout-*` 事件，见[指标门禁说明](docs/GATES.md#webhook审计和监控指标)。

> Webhook 默认只能投递到公网地址：本机、内网和云元数据地址会被拒绝（建 Webhook 时和每次连接时都检查），也不跟随重定向。接收方在内网时，请服务端管理员用 `DBOLLO_WEBHOOK_ALLOW` 放行它所在的网段。

| 请求头 | 说明 |
| --- | --- |
| `X-Dbollo-Event` | 事件名，与请求体中的 `event` 相同，如 `release.publish` |
| `X-Dbollo-Delivery` | 这条通知的唯一编号，重试时不变，接收方据此去重 |
| `X-Dbollo-Signature` | `sha256=<hex>`，算法为 `HMAC-SHA256(secret, body)`（配置了密钥时） |

通知和变更在同一个数据库事务里写入 `webhook_deliveries` 表，提交后由任一副本取出投递，发起变更的副本在投递前崩溃也不会丢：其他副本在 60 秒租约过期后接管。接收方返回非 2xx 或超时会按 1 秒、5 秒、30 秒、2 分钟、10 分钟、30 分钟重试，共 7 次（约 43 分钟）后标记为失败。投递语义是**至少一次**，请按 `X-Dbollo-Delivery` 去重；不同通知之间不保证到达顺序，请以请求体中的 `releaseId` 为准。

控制台“应用设置 → Webhook”下方的投递记录（应用负责人可见）列出每次投递的状态、尝试次数、失败原因和下次重试时间，可按状态、地址、事件筛选，点开一行能看到发出的完整内容；失败或已取消的投递可以手动重试（沿用同一个 `X-Dbollo-Delivery`）。已完成的记录保留 7 天。对应接口：`GET /api/apps/{app}/webhook-deliveries`、`POST /api/apps/{app}/webhook-deliveries/{id}/retry`。

### AI 助手（MCP）

`dbollo mcp` 是一个只读的 [MCP](https://modelcontextprotocol.io) 服务器，让 Claude Desktop、Claude Code、Cursor、VS Code 等 AI 助手查询应用、环境、命名空间、配置、发布记录和变更历史。它没有任何修改、发布或审批的工具；用你自己的 Open API 令牌或用户读取，服务端的权限检查照常生效，敏感值始终打码。支持 stdio 和 Streamable HTTP：

```bash
claude mcp add dbollo -e DBOLLO_SERVER=http://localhost:8080 -e DBOLLO_TOKEN=dbk_xxx -- dbollo mcp
```

Claude Desktop、Cursor、VS Code 的配置，工具列表和打码规则见 [MCP 接入文档](docs/MCP.md)。

## 配置参数

| 命令行参数 | 环境变量 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `-addr` | `DBOLLO_ADDR` | `:8080` | 监听地址 |
| `-data` | `DBOLLO_DATA` | `./data` | 数据目录，存放 `dbollo.db` 和 `master.key`（使用 SQLite 时） |
| `-db` | `DBOLLO_DB` | 空（SQLite） | 数据库地址：留空使用数据目录下的 SQLite；`mysql://用户:密码@主机:3306/库名` 或 `postgres://用户:密码@主机:5432/库名` 开启多副本模式 |
| `-master-key-file` | `DBOLLO_MASTER_KEY_FILE` | | 从文件读取主密钥（64 位十六进制），适合 Kubernetes Secret 挂载 |
| `-kms` | `DBOLLO_KMS` | | 主密钥改放在 Vault 或 AWS KMS：`vault-transit://密钥名`、`vault-kv://路径`、`awskms://密钥ID或alias/名字?region=区域`，见[密钥管理](docs/KEYS.md) |
| `-previous-kms` | `DBOLLO_PREVIOUS_KMS` | | 旧主密钥，只在更换主密钥或找回时用来解包装 |
| `-recovery-public-key` | `DBOLLO_RECOVERY_PUBLIC_KEY` | | RSA 恢复公钥文件，给每把数据密钥多做一份包装，用于离线找回（`dbollo keys gen-recovery-key` 生成） |
| `-node-id` | `DBOLLO_NODE_ID` | 主机名 + 随机后缀 | 副本名称，显示在 `/api/cluster` 和 `/readyz` 中 |
| `-advertise` | `DBOLLO_ADVERTISE` | | 本副本对外地址，仅用于展示 |
| `-client-auth-default` | `DBOLLO_CLIENT_AUTH_DEFAULT` | `enforce` | 新建应用没指定时的客户端鉴权模式：`enforce`（客户端必须带令牌）、`warn`（观察：不带也能拉取，但会被标出）或 `off`，见[客户端鉴权指南](docs/CLIENT-AUTH.md) |
| `-client-auth-min` | `DBOLLO_CLIENT_AUTH_MIN` | `off` | 所有应用至少按这个模式执行；设为 `warn` 可以一次性找出所有应用里没带令牌的客户端，设为 `enforce` 即全局强制 |
| `-shutdown-delay` | `DBOLLO_SHUTDOWN_DELAY` | `0` | 收到 SIGTERM 后先让 `/readyz` 返回 503、拒绝新订阅，继续服务这么久再关闭订阅并退出，让负载均衡先把本副本摘掉；Kubernetes 清单里设为 `5s` |
| `-auth-config` | `DBOLLO_AUTH_CONFIG` | | 单点登录配置文件（YAML，OIDC / OAuth2、CAS、LDAP），密钥可写成 `${环境变量}`，见 [docs/SSO.md](docs/SSO.md) |
| `-trusted-origins` | `DBOLLO_TRUSTED_ORIGINS` | 无 | 除了请求自己的 `Host` 和单点登录的 `publicUrl`，还允许哪些来源（如 `https://dbollo.example.com`，逗号分隔）从浏览器发写请求。只在反向代理改写了 `Host`、浏览器又不发 `Sec-Fetch-Site` 时需要 |
| `-trusted-proxies` | `DBOLLO_TRUSTED_PROXIES` | `127.0.0.0/8,::1/128` | 负载均衡 / 反向代理的地址或网段（逗号分隔），只有来自这些地址的请求才读 `X-Forwarded-For` / `X-Real-IP`，并从右往左取第一个不在列表里的地址；`none` 表示不信任任何代理。登录限流按这个地址计数，放在代理后面时一定要配，否则所有用户共用代理的地址 |
| `-webhook-allow` | `DBOLLO_WEBHOOK_ALLOW` | 空 | Webhook 默认只能投递到公网地址，本机、内网、链路本地（含云元数据 `169.254.169.254`）都会被拒绝。要投递到内网接收方时，在这里列出允许的地址或网段，例如 `10.20.0.0/16`；`private` 放行所有内网段 |
| `-prometheus-url` | `DBOLLO_PROMETHEUS_URL` | 空 | 指标门禁默认指标来源（名为 `default`）的 Prometheus 地址，见 [docs/GATES.md](docs/GATES.md) |
| `-metric-sources` | `DBOLLO_METRIC_SOURCES` | 空 | 多个指标来源或需要认证时用的 YAML 文件；控制台只能选这里配置的来源，不能填地址 |
| `-db-wait` | `DBOLLO_DB_WAIT` | `0` | 启动时数据库连不上就带退避重试，最多等这么久后退出；`0` 表示一直等。等待期间 `/livez` 返回 200、`/readyz` 返回 503 |
| `-demo` | | `false` | 空库启动时导入演示数据 |
| `-version` | | | 打印版本号 |
| | `DBOLLO_ADMIN_PASSWORD` | 一次性，见日志 | 首次启动时创建的 admin 密码。不设置时生成一次性密码打印到日志，首次登录必须修改（`-demo` 用 `admin123`） |
| | `DBOLLO_LOGIN_MAX_FAILURES` | `5` | 连续输错多少次密码锁定账号；`0` 关闭锁定 |
| | `DBOLLO_LOGIN_LOCK_MINUTES` | `15` | 锁定持续的分钟数 |
| | `DBOLLO_MASTER_KEY` | 自动生成 | 敏感配置主密钥，64 位十六进制；设置后不再读取 `master.key`。使用 MySQL / PostgreSQL 且没设 `-kms` 时必填（或用 `-master-key-file`），所有副本必须相同，解不开数据密钥的副本会拒绝启动 |
| | `DBOLLO_KEY_REFRESH` | `10s` | 副本重新读取数据密钥的间隔，轮换在这个时间内生效 |
| | `DBOLLO_EVENT_POLL` | `100ms` | 多副本模式下读取其他副本变更事件的间隔，决定跨节点推送延迟的上限 |
| | `DBOLLO_WEBHOOK_POLL` | `1s` | 检查到期 Webhook（其他副本留下的、等待重试的）的间隔；本副本产生的通知提交后立即投递 |
| | `DBOLLO_TZ` | `Asia/Shanghai` | 新建发布窗口时的默认时区（每个窗口也可单独设置） |

> ⚠️ 生产环境请保管好管理员密码，并妥善备份 `master.key`（或改用 `DBOLLO_MASTER_KEY`，或用 `-kms` 放到 Vault / AWS KMS）。主密钥丢失且没有恢复密钥时，已加密的敏感配置无法解密。轮换密钥、迁到 Vault 或 KMS、从 1.2 升级和找回，见[密钥管理](docs/KEYS.md)。

## 运维

- **探针**：`GET /livez` 只看进程是否在响应，给 Kubernetes 存活探针用；`GET /readyz` 只在副本启动（等数据库）和下线时返回 503，给就绪探针和负载均衡用。数据库断开时两者都保持 200，副本继续用内存里的配置服务，返回体的 `db` 字段为 `down`，指标 `dbollo_db_up` 为 0，请对这个指标告警。`/healthz` 与 `/readyz` 相同，保留给已有的负载均衡配置；它不再因为数据库断开返回 503，也不再返回数据库的错误信息
- **指标**：`GET /metrics`（Prometheus 格式），包括请求数、配置拉取数、304 次数、发布次数、推送事件数、当前订阅连接数、Webhook 成功 / 失败 / 待投递数；多副本时另有 `dbollo_leader` 和 `dbollo_cluster_events_received_total`；Go 运行时指标 `go_goroutines`、`go_memstats_heap_inuse_bytes`、`go_memstats_sys_bytes`、`go_gc_cycles_total`、`go_gc_pause_seconds_total`、`go_gc_pause_max_recent_seconds`
- **集群状态**：`GET /api/cluster`（管理员），列出各副本、存活状态、当前主节点和订阅连接数
- **备份**：SQLite 停机后复制整个数据目录即可，不停机时可用 `sqlite3 dbollo.db ".backup backup.db"`；MySQL / PostgreSQL 用各自的备份工具，同时保管好主密钥。另外可以用 `dbollo export` / `dbollo import` 按应用导出导入，找回误删的应用或搬到新集群，步骤和恢复演练见[导出导入](docs/BACKUP.md)
- **滚动升级**：多副本模式下逐个重启副本即可，数据库迁移在启动时加锁执行，多个副本同时启动也只执行一次
- **优雅退出**：收到 `SIGINT` / `SIGTERM` 后关闭所有推送连接，客户端会自动重连
- **反向代理**：SSE 需要关闭代理缓冲，例如 Nginx 中为 `/v1/watch` 设置 `proxy_buffering off;` 和足够长的 `proxy_read_timeout`
- **找回账号**：`dbollo reset-password -user 用户名 [-data 目录 | -db 地址] [-password-stdin]` 直接在数据库里设置密码

### 从 1.3 升级

1.4.0 修了安全检查发现的 3 条高危和 6 条中危问题，下面几处可能要改配置：

1. **配了 OIDC、OAuth2 或 CAS 登录，必须设置 `publicUrl`。** 不设的话服务端拒绝启动。填用户在浏览器里打开的控制台地址，所有副本相同，见[单点登录](docs/SSO.md)。只用 LDAP 的不受影响。
2. **客户端只能用 client 令牌。** 拿 Open API 令牌或告警令牌拉配置的程序，强制模式下会收到 401，其他模式下拿不到敏感值，请换成 client 令牌。
3. **用接口同步敏感配置，要有源环境的编辑权限。** 控制台的同步本来就不选敏感配置，不受影响。
4. **配了多个单点登录方式时，账号只接受建它的那个登录方式。** 另一个登录方式里的同名用户会被拒绝登录。确认是同一批人时，在那个登录方式上配 `linkProviders`，见[单点登录](docs/SSO.md#多个登录方式的同名账号)。
5. **组规则按完整名字匹配。** 身份系统发来的组是 DN 或路径时（AD 的 `memberOf`、Keycloak 打开了 Full group path），`adminGroups`、`allowedGroups`、`roles` 里只写了短名的规则不再命中，管理员会在下次登录时被取消。请改成完整的 DN 或路径；只有管理员能建组的身份系统，也可以设 `shortGroupNames: true` 保持原来的行为。
6. **OIDC 用 `email` 作用户名时，身份系统必须确认过邮箱**（`email_verified` 为 `true`）。不发这个声明的，可以设 `allowUnverifiedEmail: true`。
7. **脚本用登录会话调接口时，请求体要带 `Content-Type: application/json`。** 带 Cookie 的写请求不是 JSON 会收到 415；用 Open API 令牌的脚本不受影响。浏览器从别的站点（包括同一主域下的其他子域）发来的写请求一律 403。反向代理改写了 `Host` 时，把控制台地址加到 `DBOLLO_TRUSTED_ORIGINS`（配了 `publicUrl` 的会自动信任它）。

### 从 1.2 升级

1.3 有三处改动，升级时可能要改配置：

1. **Kubernetes 探针。** 就绪探针改用 `/readyz`，存活探针改用 `/livez`（`deploy/kubernetes` 里的清单已改好）。`/healthz` 保留，行为和 `/readyz` 相同，数据库断开时不再失败；原来靠它发现数据库故障的，请改为对新指标 `dbollo_db_up` 告警。
2. **放在负载均衡或反向代理后面时，配置 `DBOLLO_TRUSTED_PROXIES`。** 默认只信任本机发来的 `X-Forwarded-For`。不配的话，所有用户在登录限流里共用代理的地址，30 次输错就会让经这个代理的登录被限流 15 分钟；服务端日志会写明哪个地址发来了转发头但没被信任。
3. **投递到内网的 Webhook 要放行。** Webhook 默认只能投递到公网地址；已有的指向内网、本机的 Webhook 升级后会投递失败，投递记录里写明被拦截。请用 `DBOLLO_WEBHOOK_ALLOW` 放行接收方所在网段。

### 从 1.1 升级

1.2 加入了账号管理和按环境的权限，启动时自动迁移数据库。已经在用的团队要注意三点：

1. **编辑者不能再改受保护环境。** PRO（以及任何标记为受保护的环境）里，应用编辑者只能查看。升级前后请负责人给需要的人授权 PRO 可编辑（应用设置 → 成员与权限 → 调整），或由管理员取消这个环境的保护。负责人和 Open API 读写令牌不受影响。
2. **`admin123` 必须换掉。** 如果 `admin` 还在用旧的默认密码，下次登录时控制台会要求设置新密码，改之前不能做别的操作。密码规则也会拒绝 `admin123` 这类常见密码。
3. **滚动升级期间新旧版本混跑。** 还在 1.1 的副本不认识环境授权，全部副本升级完再依赖这项限制。

限定了环境的令牌，在搜索、审计日志、审批申请、定时发布和冻结里现在只看得到自己的环境。

## 性能

更完整、可复现的压测见 **[压测报告](docs/BENCHMARK.md)**：独立进程、最多 1.5 万个 SSE 长连接、裸 `net/http` 对照组和 CPU 剖析，脚本在 [`bench/`](bench/)。Dbollo 只用 2 个 CPU 核时，一次发布推到 1 万个订阅者的 P99 为 83–113 ms，每个连接约 40 KB，1 万个空闲连接只用 0.01–0.02 核，GC 最长停顿不到 3 ms。

下表是早期的进程内测试（`make load`）。

在一台 4 核云主机上，服务端、数据库与压测程序同机运行（`make load`、`make load-cluster`）。2000 个 SSE 订阅连接，发布一次，统计所有订阅者收到推送的耗时（含发布接口本身耗时）；拉取为 32 并发：

| 部署 | 推送 p50 | 推送 p99 | 配置拉取 | 拉取命中 304 |
| --- | --- | --- | --- | --- |
| SQLite 单机 | 16.8 ms | 22.3 ms | 约 50,000 次/秒 | 约 61,000 次/秒 |
| PostgreSQL 17 单副本 | 40.4 ms | 46.3 ms | 约 46,000 次/秒 | 约 59,000 次/秒 |
| PostgreSQL 17 三副本 | 45.5 ms | 86.6 ms | 约 54,000 次/秒 | 约 64,000 次/秒 |
| MySQL 8.4 单副本 | 31.6 ms | 37.2 ms | 约 50,000 次/秒 | 约 60,000 次/秒 |
| MySQL 8.4 三副本 | 54.4 ms | 117.5 ms | 约 53,000 次/秒 | 约 60,000 次/秒 |

- 三副本时订阅者均匀分布在三个副本上，发布落在其中一个，另外两个副本在下一次事件轮询（默认 100 ms）时收到变更，实测跨副本唤醒约 30 ms。
- 三个副本与数据库在同一台 4 核机器、同一进程中运行，所以拉取吞吐没有随副本数增加；实际部署时拉取由各副本的内存缓存直接返回，吞吐大致随副本数增长。
- 单个订阅者的推送延迟约 1 ms。
- 故障切换（3 个进程 + 负载均衡的自动化测试）：强杀 Go SDK 正在连接的副本后，SDK 约 1 秒后重连到其他副本并收到新发布；主节点被杀后由其他副本在 10 秒租约内接管。

作为参照，Apollo 默认每 1 秒扫描一次数据库发现新发布。以上数据只说明数量级，实际结果取决于硬件和网络；更大规模见[压测报告](docs/BENCHMARK.md)。

## 与 Apollo 对比

| 维度 | Dbollo | Apollo |
| --- | --- | --- |
| 部署 | 😄 一个二进制管理全部环境，默认内嵌 SQLite，不装 MySQL 也能跑 | 😢 每个环境一套 Config / Admin Service，另有 Portal、Meta Server、Eureka；四个环境至少 5 个数据库 |
| 推送 | 😄 进程内事件 + SSE，单个订阅者约 1 毫秒收到；多副本之间约 30 毫秒 | 😢 默认每秒扫描一次数据库，最多晚约 1 秒，数据库被所有 Config Service 持续轮询 |
| 灰度 | 😄 按比例（稳定分桶）、IP / CIDR、实例标签 | 😢 只能精确匹配 IP、标签、AppId，没有按比例灰度 |
| 发布校验 | 😄 语法 + JSON Schema（类型、范围、必填），不合规的配置发不出去 | 😢 只检查格式能否解析，类型和范围错了照样能发 |
| 敏感配置 | 😄 AES-256-GCM 加密存储、界面打码、每次查看明文都记审计 | 😢 明文存储、明文展示 |
| 回滚 | 😄 回滚到任意历史版本，可同时恢复草稿 | 😢 界面只能回滚到上一个版本 |
| 审批 | 😄 发布申请单、禁止自己批自己、草稿一改申请自动失效、全程审计 | 😢 只有发布审核，没有申请单和失效检测 |
| 控制台 | 😄 React 18 + TypeScript + shadcn/ui，浅色 / 深色主题 | 😢 AngularJS 1.x |

表里只列两边都有、且 Dbollo 更强的地方。Apollo 有多年大规模生产验证和更大的社区，官方提供 .NET 客户端、社区 SDK 更多；单点登录和环境间同步配置两边都有。这些方面 Apollo 更成熟或与 Dbollo 相当。Apollo 的完整分析见[设计说明](docs/DESIGN.md#1-apollo-分析)。

## 从 Apollo 迁移

`dbollo import-apollo` 一条命令就能把 Apollo 的应用、环境、集群、命名空间（含公共命名空间和关联关系）和**已发布**的配置导进 Dbollo。可以先预览再导入，也可以重复执行：再跑一次只会同步 Apollo 那边新的变化。

### 导入配置

读取 Apollo 有三种方式，选一种：

| 方式 | 参数 | 适合 |
| --- | --- | --- |
| 直接读 ConfigDB | `--apollo-db 环境=DSN`，每个环境一个 | 能连上 Apollo 数据库时首选。只需要只读账号，能准确认出公共命名空间属于哪个应用 |
| Open API | `--apollo-portal URL --apollo-token TOKEN` | 拿不到数据库权限时。token 在 Apollo「开放平台授权管理」里创建，并授权给要导入的应用 |
| 快照文件 | `--snapshot FILE` | Apollo 和 Dbollo 网络不通时。先在能连 Apollo 的机器上用 `--export FILE` 导出，再拷过去导入 |

```bash
export DBOLLO_PASSWORD=...   # Dbollo 用户的密码，默认用户 admin（--user 修改）

# 1. 预览：只对比，不写入
dbollo import-apollo \
  --apollo-db DEV=mysql://reader:***@10.0.0.5:3306/ApolloConfigDB \
  --apollo-db PRO=mysql://reader:***@10.0.1.5:3306/ApolloConfigDB \
  --server http://dbollo.internal:8080 --dry-run

# 2. 确认无误后去掉 --dry-run 正式导入。之后随时可以再跑，只会同步变化
```

输出会列出要创建的应用、集群、命名空间和关联，以及每个命名空间实例的结果：将发布、已发布、待审批、无变化、跳过或失败，并带上新增、修改、删除的 key。有失败时退出码为 1，`--report FILE` 可以另存一份 JSON 报告。

对应关系：

| Apollo | Dbollo |
| --- | --- |
| AppId | 应用 ID，默认转成小写（`SampleApp` → `sampleapp`），可用 `--app-map SampleApp=sample-app` 改名 |
| 环境 | 同名环境，可用 `--env-map PROD=PRO` 对应。Dbollo 里没有的环境会报错，加 `--create-envs` 自动创建 |
| 集群 | 同名集群，缺的自动创建 |
| 私有命名空间 | 同名命名空间，保留后缀（如 `datasource.json`）。properties、json、yaml / yml 格式不变，xml 和 txt 按文本保存 |
| 公共命名空间与关联 | 公共命名空间与关联覆盖，Apollo 关联层的发布成为 Dbollo 的覆盖层 |
| 最新一次有效发布 | 写入草稿后发布为新版本，版本备注里记下 Apollo 的发布名和时间 |
| 配置项注释 | 配置项注释 |

常用参数：`--apps`、`--envs` 只导入一部分；`--no-publish` 只写草稿不发布；`--secret-keys default` 把密码、token 一类的 key 设为敏感配置。注意敏感配置只有带令牌的客户端才能读到，先给应用配好令牌再用。新建的应用按服务端默认要求客户端令牌（出厂为强制），想先不要求可以加 `--client-auth warn` 或 `off`，已有应用不受影响。完整参数见 `dbollo import-apollo -h`。

导入过程的保护：

- 通过 Dbollo 的管理 API 写入，和在控制台操作一样经过权限、校验、审计、推送和 Webhook，单机和多副本都适用。
- 每个命名空间先整体替换草稿再发布；和 Dbollo 当前版本一致的不会再发新版本，所以重复执行不会多出版本。
- Dbollo 里有人改过但还没发布的命名空间会跳过，确认可以覆盖再加 `--overwrite-drafts`。
- 开启了发布审批的命名空间会提交发布申请；被发布窗口或变更冻结拦下的报失败，草稿已经写入。
- 读取 Apollo 只用查询，不会改动 Apollo。快照文件里是明文配置，权限设为 0600，用完请删除。

### 不会导入或有差异的地方

- 灰度分支和未发布的修改：只导入最新一次有效发布，结果里会提示这两种情况。
- 用户、权限、Open API 令牌和发布历史。
- Dbollo 存不了的 key（只允许字母、数字和 `_ . - : [ ] / @`）：默认让这个命名空间失败，加 `--skip-invalid-keys` 跳过这些 key。
- Apollo 关联层发布的 JSON / YAML 会整篇替换公共层，Dbollo 会深度合并，公共层独有的字段会保留下来。结果里会提示核对。
- Apollo 的关联按环境和集群生效，Dbollo 的关联按应用生效，所有环境都会拿到公共配置。
- 用 Open API 读取 Apollo 2.5 以前的版本时，查不到公共命名空间属于哪个应用。只出现在一个应用里时按那个应用处理并提示；出现在多个应用里时用 `--public-owner TEST1.redis=InfraCommon` 指定，或者改用 `--apollo-db`。

### 实测

[`deploy/apollo-e2e/run.sh`](deploy/apollo-e2e/) 会用 Docker 起一套 DEV、PRO 两个环境的 Apollo 2.4.0，造好 4 个应用、6 种格式、公共命名空间和覆盖、额外集群、灰度分支和未发布的修改，然后分别用 Open API 和 ConfigDB 导入两个全新的 Dbollo，再逐个比较客户端从两边拿到的配置。35 个命名空间实例里 33 个完全一致，另外 2 个是上面列出的预期差异（跳过的 key、YAML 关联的深度合并）；第二次导入没有任何改动。目前只在 Apollo 2.4.0 上实测过；直读 ConfigDB 用到的表和字段在 Apollo 1.x 里也有，但没有实测。

### 切换客户端

Apollo 客户端不能直接连 Dbollo（接口不同），需要换成 Dbollo SDK：

| Apollo | Dbollo |
| --- | --- |
| Portal / Open API Token | 控制台 / “Open API 读写与发布”令牌 |
| Java 客户端、`@Value` 热更新 | Java SDK、Spring Boot Starter |
| `@ApolloConfigChangeListener` | `addChangeListener` / `DbolloConfigChangedEvent` |
| 灰度规则 | 灰度（另外支持比例） |
| 发布审核 | 发布审批 |

1. 用 `import-apollo` 导入配置，在控制台核对。
2. 把应用的客户端依赖换成 Dbollo SDK，先在测试环境用灰度验证，再逐个环境切换。
3. 切换期间以 Apollo 为准，Apollo 上的改动再跑一次导入就会同步过来。全部切换完成后，停掉 Apollo 上的修改。

## 测试与质量

```bash
make test           # Go vet + 竞态检测下的全部 Go 测试 + 前端类型检查与单元测试
make test-postgres  # 在 PostgreSQL 上跑全部 Go 测试，含集群与故障切换（DB_POSTGRES 指定地址）
make test-mysql     # 在 MySQL 上跑全部 Go 测试（DB_MYSQL 指定地址）
make test-java      # Java SDK 单元测试 + 对真实服务端的集成测试（JDK 17+、Maven）
make test-python    # Python SDK 测试（Python 3.10+，先 pip install -e "sdk/python[test]"）
make test-node      # Node.js SDK 测试（Node.js 20+）
make load           # 本地压测
make load-cluster   # 三副本压测，需设置 DBOLLO_TEST_DB
make bench          # 完整压测（docs/BENCHMARK.md），独立进程，PostgreSQL / MySQL 用 Docker
```

每次推送到 main，GitHub Actions 会跑 10 个任务：服务端与控制台、MySQL 8.4 与 PostgreSQL 17 上的全部 Go 测试（含集群与 3 进程故障切换）、对真实 Keycloak、CAS 和 OpenLDAP 的单点登录测试（[`deploy/sso-dev`](deploy/sso-dev)）、Java SDK（Java 17 + Spring Boot 3.5、Java 21 + Spring Boot 4.2）、Python SDK（3.10、3.13）、Node.js SDK（20、22）。SDK 的集成测试都连接用仓库代码构建的真实服务端。

| 模块 | 覆盖内容 |
| --- | --- |
| core | 发布与拉取、Schema 拦截、敏感值加密 / 打码 / 鉴权、任意版本回滚、比例灰度分布、审批流程、权限与令牌、集群回退、环境对比与同步、全局搜索、公共命名空间合并与推送、发布窗口、冻结、定时发布、灰度期间全量、数据库迁移、Webhook 落库投递与崩溃接管 |
| httpapi | 控制台完整流程、SSE 与长轮询推送、Webhook 签名与投递编号、冻结返回 409 与紧急发布、定时发布执行、改密码 |
| 集群 | 跨副本推送、共享在线实例、主节点唯一与接管、定时发布只执行一次、并发启动与并发发布、主密钥不一致拒绝启动、3 进程故障切换 |
| sso | 配置解析与 `${变量}`、组到角色映射、声明读取、CAS 响应解析；对假身份系统跑完整的 OIDC / OAuth2 / CAS 登录（伪造回调、state 重放、nonce 错误、跳转到外部地址）；对 OpenLDAP 跑 LDAP；`deploy/sso-dev` 对真实 Keycloak、CAS、OpenLDAP 端到端检查 |
| 密钥 | 从 1.1 数据库导入、在线轮换与后台重新加密（中断续跑、同时只有一个执行者、另一副本读到新密钥）、销毁的拒绝条件、更换主密钥、恢复密钥找回；CI 里用真实 Vault 和 LocalStack 测 Vault Transit / KV 与 AWS KMS |
| formats | properties 往返、各格式校验、差异计算、JSON / YAML / text 合并 |
| SDK | Go、Java（27 个）、Python（28 个）、Node.js（30 个）：灰度推送、敏感配置与令牌、长轮询、鉴权、宕机从缓存启动后自动重连、推送延迟 |
| web | 路径转义、灰度规则描述、发布窗口描述、时间格式化、错误对象 |

## 项目结构

```
dbollo/
├── server/                    # Go 服务端（模块 github.com/Chenfyuan/dbollo/server）
│   ├── cmd/dbollo/            # 启动入口
│   ├── internal/core/         # 领域服务：发布、灰度、审批、公共命名空间、发布管控、权限、审计、Webhook
│   ├── internal/formats/      # 多格式解析、JSON Schema 校验、差异、合并
│   ├── internal/push/         # 进程内推送中心（跨副本由 core 的事件表转发）
│   ├── internal/secure/       # 加密、会话、令牌
│   ├── internal/httpapi/      # HTTP 接口与指标
│   ├── internal/apolloimport/ # dbollo import-apollo：从 Apollo 导入
│   ├── internal/mcpserver/    # dbollo mcp：给 AI 助手用的只读 MCP 服务器
│   ├── internal/webui/        # 内嵌的前端构建产物
│   └── sdk/dbollo/            # Go SDK
├── sdk/java/                  # Java SDK 与 Spring Boot Starter（Maven）
├── sdk/python/                # Python SDK（同步 + asyncio）
├── sdk/node/                  # Node.js SDK（TypeScript，ESM + CommonJS）
├── web/                       # React + TypeScript 控制台（shadcn/ui + Tailwind）
├── deploy/                    # docker-compose 与 Kubernetes 多副本部署示例，Apollo 导入实测脚本
├── docs/                      # 设计说明与截图
├── scripts/dist.sh            # 多平台发行包构建
├── Dockerfile
└── Makefile
```

## 常见问题

<details>
<summary><b>Apollo 的客户端能直接连 Dbollo 吗？</b></summary>

不能。Dbollo 的长轮询沿用了 Apollo 的思路，但接口路径和参数不同。请使用 Dbollo 的 SDK，或直接调用 HTTP 接口。配置可以用 `dbollo import-apollo` 一次导入，见[从 Apollo 迁移](#从-apollo-迁移)。
</details>

<details>
<summary><b>SQLite 单机能用于生产吗？</b></summary>

可以用于对可用性要求不高的场景。SQLite 模式没有高可用，服务端停机期间不能发布，但已经运行的应用不受影响，新启动的应用会从 SDK 本地缓存读取配置。需要高可用时换成 MySQL / PostgreSQL 多副本，只需设置 `DBOLLO_DB`。
</details>

<details>
<summary><b>Dbollo 挂了，业务应用会怎样？</b></summary>

已经启动的应用继续使用内存中的配置；新启动的应用从本地缓存（`CacheDir` / `cache_dir`）读取上次的配置。SDK 会自动重连，服务恢复后补齐期间的变更。Spring Boot Starter 在服务端和缓存都拿不到配置时默认阻止启动，可以用 `fail-fast: false` 关闭。
</details>

<details>
<summary><b>主密钥丢了怎么办？</b></summary>

配了离线恢复密钥（`-recovery-public-key`）的话，用恢复私钥和 `dbollo keys rewrap` 把数据找回到一把新主密钥上，步骤见[密钥管理 · 备份与找回](docs/KEYS.md#备份与找回)。没有恢复密钥时，已加密的敏感配置无法再解密，只能重新录入。请把主密钥和数据库备份分开妥善保存，或者放在 Vault / AWS KMS 里。
</details>

<details>
<summary><b>为什么用 SSE 而不是 WebSocket 或 gRPC？</b></summary>

SSE 就是普通的 HTTP 响应，能穿过大多数代理和网关，用 curl 就能调试，还自带断线重连语义。唯一要注意的是反向代理要关闭缓冲。SSE 不通时，Java、Python、Node.js SDK 会自动退回长轮询；Go SDK 只用 SSE，断线后自动重连。
</details>

<details>
<summary><b>一个实例能撑多少客户端？</b></summary>

Dbollo 只用 2 个 CPU 核时，1 万个同时订阅的 SSE 连接推送 P99 为 83–113 ms，内存约 0.4 GB；SQLite 单机 1.5 万连接 P99 为 131 ms，详见[压测报告](docs/BENCHMARK.md)。拉取请求由内存缓存直接返回（按发布版本缓存编码好的响应），每个 CPU 核每秒约 5–6 万次。连接数更多时可以用多副本分摊。
</details>

<details>
<summary><b>多副本模式下写操作会冲突吗？</b></summary>

不会。所有写事务在数据库中串行执行，版本号不会重复。配置发布是低频操作，测试中 4 个副本同时做 40 次编辑和发布，结果完整一致。
</details>

<details>
<summary><b>支持单点登录吗？</b></summary>

支持 OIDC / OAuth 2.0（Keycloak、Okta、Azure AD 等）、CAS 和 LDAP / Active Directory，可以同时配置多个。首次登录自动建号，组映射到管理员和应用角色，Dbollo 自己的账号密码登录可以只留给管理员。公司相关的地址和密钥都写在你自己填的 YAML 配置文件里。见[单点登录配置说明](docs/SSO.md)。
</details>

## 项目状态与路线图

Dbollo 是一个新项目，1.0.0 于 2026-12-18 发布，之后的功能记在 [CHANGELOG](CHANGELOG.md) 的“未发布”部分。目前的情况：

- 服务端、控制台和四个 SDK 都有自动化测试，CI 在 SQLite、MySQL 和 PostgreSQL 上全部通过；
- docker-compose 三副本示例在本地跑通过（PostgreSQL + 3 副本 + Nginx，在一个副本发布、另一个副本上的 SSE 订阅收到推送）；
- 仓库的 Dockerfile 和 Kubernetes 三副本清单在单节点 k3s 上实测过（[部署实测报告](docs/DEPLOY-TEST.md)），多节点、Ingress 和云负载均衡还没在真实集群里验证；
- 1.0 之后新增的控制台页面（公共命名空间、发布管控、账号设置、Webhook 投递记录）只做过类型检查、单元测试、构建和接口冒烟测试，还没有人工在浏览器里逐页验收；
- 从 1.2.0 起，Docker 镜像由打标签触发的 Publish 工作流发布到 ghcr.io。同一个工作流也会把 Java、Python、Node.js SDK 发到 Maven Central、PyPI、npm，在这几个发布账号配好之前，SDK 请按各自 README 从源码安装。

已知限制：

- SQLite 模式没有高可用，依靠客户端本地缓存保证服务端短暂不可用时业务不受影响；
- 多副本模式下写操作串行执行；数据库本身的高可用需要用 MySQL / PostgreSQL 自己的主从或托管服务保证；
- 多副本模式下其他副本的变更最迟在一次事件轮询（默认 100 ms）后推送；副本被强杀时，连在它上面的客户端要等 SDK 重连（首次约 1 秒）；副本卡死但连接没断时，SDK 要等事件流静默 70 秒才换副本；
- Webhook 至少投递一次，极少数情况下会重复，不同通知之间不保证顺序；
- 公共命名空间发布时，只触发公共命名空间所属应用的 Webhook，关联应用的 Webhook 不会收到通知（客户端推送不受影响）；
- JSON 合并后的输出按 key 排序；YAML 被覆盖的节点上的注释不会保留；
- 定时发布每秒检查一次，精度约 1 秒；服务端停机期间到点的定时发布会在启动后补发（仍会检查窗口和冻结）；
- 修改密码后，该账号在所有副本上的其他登录立即失效；访问令牌不受影响，需要时请单独吊销。

路线图：

- [x] 存储层支持 MySQL / PostgreSQL，多副本部署
- [x] 公共命名空间与关联覆盖
- [x] Java SDK 与 Spring Boot 集成
- [x] Python、Node.js SDK
- [x] 定时发布、发布窗口与变更冻结
- [x] Webhook 可靠投递与投递记录
- [x] 控制台修改密码
- [x] 从 Apollo 导入配置（`dbollo import-apollo`）
- [x] 单点登录：OIDC / OAuth2、CAS、LDAP（[配置说明](docs/SSO.md)）
- [x] 给 AI 助手用的只读 MCP 服务器（`dbollo mcp`）
- [x] 账号管理（停用、删除、重置密码、登录锁定）和按环境的权限
- [x] 发布 Docker 镜像（ghcr.io）
- [x] 按应用 / 环境导出导入配置（`dbollo export` / `dbollo import`，[说明](docs/BACKUP.md)）
- [ ] SDK 发布到 Maven Central、PyPI、npm（流程已就绪，等账号配置）

1.4 指标门禁与 2.0 AI 配置（细节、先后顺序和工作量见 [路线图](docs/ROADMAP.md)）：

- [x] 1.4 指标门禁：灰度期间按 Prometheus 指标或告警自动暂停、撤销（[说明](docs/GATES.md)）
- [x] 1.4 渐进式自动灰度：按步长放量，每步过门禁
- [x] 2.0 AI 命名空间类型 `prompt`、`model-route`（[说明](docs/AI-CONFIG.md)）
- [x] 2.0 版本标签 `stable` / `canary`（[说明](docs/AI-CONFIG.md#版本标签)）
- [ ] 2.0 SDK 效果上报，按质量分、成本、延迟、错误率自动灰度
- [ ] 2.0 发布前评测关卡，结果写进审批单
- [x] 2.0 模型 API Key 到期提醒（[说明](docs/AI-CONFIG.md#模型-api-key-的到期提醒)）
- [ ] 2.0 按应用和环境的调用额度与成本上限
- [x] 2.0 MCP 解释某个值的来源（`explain_value`）
- [x] 2.0 按 key 的修改历史（控制台、Open API、MCP `get_key_history`）
- [x] 2.0 只能写草稿、提交申请的 `mcp:draft` 令牌（[说明](docs/MCP.md#让-agent-改草稿--drafts)）
- [ ] 2.0 配置版本写进 OpenTelemetry / Langfuse 链路

## 参与贡献

欢迎提交 Issue 和 Pull Request。开发环境、代码规范和提交流程见 [CONTRIBUTING.zh-CN.md](CONTRIBUTING.zh-CN.md)。提交前请运行 `make test`，Go 代码需经过 `gofmt`。

## 安全

如果发现安全问题，请不要公开提交 Issue，按 [SECURITY.md](SECURITY.md) 里的方式私下报告。

## 许可证与致谢

Dbollo 采用 [Apache License 2.0](LICENSE) 开源。

Dbollo 的模型和很多设计都受 [Apollo](https://github.com/apolloconfig/apollo) 启发，感谢 Apollo 团队和社区多年的工作。

## Star History

<a href="https://www.star-history.com/#Chenfyuan/dbollo&Date">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=Chenfyuan/dbollo&type=Date&theme=dark" />
    <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=Chenfyuan/dbollo&type=Date" />
    <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=Chenfyuan/dbollo&type=Date" />
  </picture>
</a>

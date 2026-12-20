# Dbollo 部署实测报告

[English](DEPLOY-TEST.en.md) · 简体中文

> 测试日期：2026-12-20 · 代码版本：`main`（ee33885）加本次修复 · 测试工具：[`deploy/soak/`](../deploy/soak/)

这份报告回答一个问题：仓库里的 Dockerfile 和 Kubernetes 三副本清单能不能直接用，副本重启、被杀、卡死、滚动更新时客户端会怎样。之前只有 docker-compose 三副本跑通过，Dockerfile 和 Kubernetes 清单都没实际跑过。

## 1. 结论

| 场景 | 结果 |
| --- | --- |
| 用仓库 Dockerfile 构建 | 成功，镜像 38 MB（压缩后 11 MB），以 uid 10001 非 root 运行，自带健康检查 |
| Docker 单机，发布时重启容器 | 客户端 1 秒后重连，30 次发布全部推到；删掉容器、用同一个卷重建后应用和配置都在 |
| Kubernetes 原样部署三副本 + PostgreSQL | 一次成功，3 个副本同时启动时只建了一次表和管理员 |
| 跨副本推送（在 A 发布，客户端连 B） | 平均 50–60 ms，最长约 105 ms |
| 删除客户端所连的 Pod、SIGKILL 它的进程、删除主节点 | 都是 1 秒后重连，100 次发布没有一次失败或漏推 |
| 滚动更新 | 修复前：222 次发布有 1 次失败，客户端 3 秒才连上。修复后：连续两轮滚动更新，293 次发布 0 失败，客户端每次 1 秒重连 |
| 副本卡死（进程冻结，连接不断开） | 修复前：Go SDK 一直挂在卡死的副本上，收不到任何推送，只能等存活探针约 60 秒后重启 Pod；如果节点断网、kubelet 也救不了，会一直挂下去。修复后：事件流静默 70 秒后 SDK 自动换到别的副本 |
| docker-compose 三副本逐个重启 | 126 次发布 0 失败，客户端最终与服务端一致 |

所有场景结束时，客户端手里的配置都和服务端最新发布一致。

## 2. 发现并修好的问题

1. **滚动更新会丢请求。** 副本收到 SIGTERM 后立刻取消所有请求再退出，而 Kubernetes 要过一会儿才把它从 Service 里摘掉，这期间发来的请求被拒绝或中断。实测一次发布请求返回 EOF，客户端重连时也碰到 `connection refused`。
   现在副本收到 SIGTERM 后分三步下线：先让 `/healthz` 返回 503、拒绝新的订阅（返回 503，客户端去连别的副本），继续服务其他请求 `DBOLLO_SHUTDOWN_DELAY`（Kubernetes 清单里设为 5 秒）；然后关闭已有的订阅；最后等正在处理的请求做完再退出。默认等待时间是 0，单机和 docker-compose 行为不变，只是不再中断正在处理的请求。
2. **Go SDK 会挂在卡死的副本上。** Java、Python、Node.js SDK 在事件流 70 秒没有数据时会重连，Go SDK 没有这个超时。现在 Go SDK 新增 `Options.IdleTimeout`（默认 70 秒，服务端每 20 秒发一次心跳），等响应头时也算在内。
3. **Kubernetes 清单没法设置管理员密码。** 现在可以在 Secret 里加可选的 `admin-password`，不加时仍是 `admin123`。`terminationGracePeriodSeconds` 从 15 秒调到 20 秒，给下线等待留出时间。
4. **启动日志说反了。** 设置了 `DBOLLO_ADMIN_PASSWORD` 时，日志仍提示“设置 DBOLLO_ADMIN_PASSWORD 来选择密码”。现在会说明用的是哪个密码。

新增的测试：`internal/httpapi/drain_test.go`（下线时 `/healthz`、新订阅、已有订阅和长轮询的行为），`sdk/dbollo/backoff_test.go` 里的静默超时和心跳保活测试。全部 Go 测试在 SQLite 和 PostgreSQL 17 上开着竞态检测通过。

## 3. 测试环境

- 一台 4 核、15 GB 内存的云端 Linux 虚拟机，Docker 29.10。
- Kubernetes：k3s v1.34.1，**单节点**，用 Docker 作容器运行时，flannel 网络，local-path 存储。本来计划用 kind，但这台机器是 cgroup v1，而且不允许在容器里再起容器，kind 起不来，所以改成直接在主机上跑 k3s。这台机器还不允许把进程的 oom_score_adj 调成负数，测试时给 runc 包了一层把负值改成 0，这只影响内存紧张时谁先被杀，与本次测试无关。
- PostgreSQL 17（集群内 StatefulSet，1 个副本）。
- 镜像：用仓库 Dockerfile 构建。这台机器出网要经过一个会替换 TLS 证书的代理，所以构建时在两个编译阶段额外放进了代理的 CA 证书；最终运行的镜像层和仓库 Dockerfile 完全一样。
- 客户端：Go SDK，通过 Service 的 ClusterIP 连接（kube-proxy 随机分到某个副本）。

## 4. 测试方法

[`deploy/soak`](../deploy/soak/) 是一个小程序：用 admin 登录，在 DEV 环境每隔一段时间发布一次 `probe.value`，同时用 Go SDK 订阅，记录每次发布多久推到客户端、客户端何时断开和重连，最后比较客户端和服务端的值。

```bash
cd deploy/soak
# 跨副本推送：在 A 发布，客户端连 B
go run . -admin http://10.42.0.5:8080 -watch http://10.42.0.6:8080 -dur 20s -every 1s soak
# 通过 Service 持续发布，同时在另一个终端杀 Pod 或滚动更新
go run . -admin http://SERVICE_IP:8080 -dur 90s -every 300ms soak
```

每个场景的操作：

| 场景 | 操作 |
| --- | --- |
| Docker 重启 | `docker restart -t 15 dbollo`；之后 `docker rm` 再用同一个卷 `docker run` |
| 删除 Pod | 用 `GET /api/cluster` 找到有订阅的副本，`kubectl delete pod --grace-period=0 --force`；18 秒后再删当时的主节点 |
| 进程被杀 | 对客户端所连副本的容器 `docker kill -s KILL` |
| 副本卡死 | 对客户端所连副本的容器 `docker pause`，约 100 秒后恢复；修复后复测时临时去掉了存活探针，模拟节点断网时 kubelet 无法重启 Pod |
| 滚动更新 | `kubectl rollout restart deploy/dbollo`，每 300 ms 发布一次 |

## 5. 详细结果

### 5.1 Docker

```
镜像：37.8 MB（压缩后 10.8 MB）  用户：uid=10001(dbollo)  健康检查：healthy
发布中重启容器：30 次发布，30 次推到，平均 17 ms，最长 435 ms；客户端断开 1.005 s 后重连
重建容器（同一个卷）：应用和配置都在，发布版本号接着原来的往下排
```

### 5.2 Kubernetes

| 场景 | 发布次数 | 失败 | 客户端重连 | 推送平均 / 最长 | 结束时一致 |
| --- | --- | --- | --- | --- | --- |
| 跨副本（1 s 一次） | 20 | 0 | 不断开 | 60 ms / 106 ms | 是 |
| 跨副本（0.5 s 一次） | 19 | 0 | 不断开 | 52 ms / 105 ms | 是 |
| 删除客户端所连 Pod + 删除主节点 | 60 | 0 | 1.005 s | 41 ms / 535 ms | 是 |
| SIGKILL 客户端所连副本 | 40 | 0 | 1.004 s | 33 ms / 520 ms | 是 |
| 滚动更新（修复前） | 222 | 1 | 2.965 s（第一次碰到 connection refused） | 74 ms / 2.3 s | 是 |
| 两轮滚动更新（修复后） | 293 | 0 | 1.006 s、1.007 s | 58 ms / 145 ms | 是 |
| 副本卡死（修复前，有存活探针） | 45 | 1 | 卡住 56 s，靠存活探针重启 Pod | 21 次没有及时推到 | 是（Pod 重启后） |
| 副本卡死（修复后，无存活探针） | 45 | 2 | 静默 70 s 后自动换副本 | 22 次没有及时推到 | 是 |

说明：

- 重连那一秒内的几次发布，客户端重连后直接拿到最新版本，中间值不会逐个推到，这是预期行为，客户端最终的值是对的。
- 副本卡死时失败的发布，是 Service 还没把卡死的 Pod 摘掉、请求被分到它上面后超时（就绪探针每 5 秒一次，连续 3 次失败才摘掉）。
- 副本卡死时客户端最多要等 70 秒才换副本。需要更快可以调小 `IdleTimeout`，但不要小于服务端心跳间隔（20 秒）的两倍。

### 5.3 docker-compose

```
3 个副本依次 restart（间隔 4 秒），每 300 ms 发布一次：126 次发布，0 失败，客户端最终与服务端一致
```

## 6. 没有测到的

这是一台机器上的模拟，下面这些只能在真实环境里验证：

- **多节点**：所有 Pod 都在同一个节点上，`topologySpreadConstraints` 没有实际效果，跨节点网络、节点宕机和节点排空（PodDisruptionBudget）都没测。
- **Ingress**：这台机器拉不到 ingress-nginx 的镜像，清单里关闭缓冲和读超时的注解没有验证。
- **云负载均衡**：没有经过真实的 LB，空闲连接被 LB 断开等情况没测。
- **真实存储和数据库**：PostgreSQL 跑在本地盘上的单副本，没有测主从切换、托管数据库和 MySQL。
- **其他运行时**：k3s 用的是 Docker 运行时和 cgroup v1，没有在 containerd + cgroup v2（大多数新集群的默认）上跑。
- **长时间运行**：每个场景只跑了 1–2 分钟。
- **其他语言的 SDK**：只用 Go SDK 测了故障切换；Java、Python、Node.js SDK 本来就有静默超时，这次没有在集群里实测。

上线前建议先在真实集群里挑一个非核心应用试跑一两周。

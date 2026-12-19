# Dbollo benchmark / 压测工具

这里是 [压测报告](../docs/BENCHMARK.md) 用的压测程序和脚本，任何人都可以在自己的机器上复现。

This directory holds the load generator and the script behind the [benchmark report](../docs/BENCHMARK.md) ([English](../docs/BENCHMARK.en.md)).

## 组成

| 文件 | 作用 |
| --- | --- |
| `main.go` | 压测程序 `dbollo-bench`，独立 Go 模块，只用标准库，只通过公开 HTTP 接口访问服务端，可以放在另一台机器上跑 |
| `run.sh` | 一键脚本：编译服务端和压测程序，按场景启动独立的 dbollo 进程（以及 Docker 里的 PostgreSQL / MySQL），跑完把结果写成 JSON |
| `results/` | 每次正式压测的原始结果（JSON）和机器信息 |

## 三个场景

1. **pull**：客户端拉取配置（`GET /v1/configs/...`，50 个 key），分别测不带 ETag（200，返回完整内容）和带 ETag（304），记录吞吐和 P50 / P90 / P99 / P99.9 延迟。
2. **publish**：每个并发各自修改一个命名空间里的一个 key 并发布（`PUT .../items/k` + `POST .../publish`），记录每秒发布次数和延迟。
3. **watch**：分步打开 SSE 长连接（默认 1000 → 5000 → 10000），每一步先空闲 45 秒（覆盖 20 秒一次的心跳）测 CPU，再读服务端内存和 goroutine 数，然后发布 5 次，记录每次发布从调用发布接口开始，到每个订阅者收到推送的时间。多副本时连接平均分到各副本，发布只打到第 1 个副本，所以其余副本上的订阅者走的是跨副本通知。

服务端的内存、goroutine 和 GC 停顿来自 `/metrics`（`go_goroutines`、`go_memstats_*`、`go_gc_*`）；RSS 和 CPU 来自 `/proc/<pid>`，所以只有压测程序和服务端在同一台机器上时才有。

## 运行

需要 Go、Docker（PostgreSQL / MySQL 场景）、`taskset`，以及足够的文件句柄数（最大连接数 + 1000）。

```bash
bench/run.sh                    # 全部场景：sqlite pg1 pg3 mysql1 mysql3
bench/run.sh sqlite             # 只跑 SQLite 单机
WATCHERS=1000,5000,10000,15000 bench/run.sh sqlite
```

可调的环境变量：`WATCHERS`、`ROUNDS`、`IDLE`、`PULL_CONC`、`PULL_DUR`、`PUB_CONC`、`PUB_DUR`、`OUT`（结果目录）。

单副本场景下，dbollo 固定在 CPU 0–1，压测程序和数据库在其余 CPU 上，所以单机数字的含义是“dbollo 用 2 个核”。三副本场景是 3 个独立的 dbollo 进程，和数据库、压测程序一起共用全部 CPU，不做绑核。

也可以直接对任意已部署的实例跑压测程序：

```bash
cd bench && go build -o dbollo-bench .
./dbollo-bench -urls http://10.0.0.1:8080,http://10.0.0.2:8080 -pass '<admin 密码>' \
  -run pull,watch -watchers 1000,10000 -out result.json
```

它会创建一个名为 `bench` 的应用和若干 `pub-NNN` 命名空间，请不要对生产实例运行。

## Usage (English)

`bench/run.sh [setup...]` builds the server and the load generator, starts separate dbollo processes for each setup (`sqlite`, `pg1`, `pg3`, `mysql1`, `mysql3`; PostgreSQL 17 and MySQL 8.4 run in Docker) and writes one JSON file per setup to `bench/results/<date>/`. A single replica is pinned to CPUs 0–1 with the load generator and the database on the remaining CPUs; three replicas share all CPUs. `dbollo-bench` itself only uses the public HTTP API and can target any deployment (`-urls`, `-pass`); it creates an app called `bench`, so do not point it at production.

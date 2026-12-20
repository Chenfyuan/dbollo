# Dbollo benchmark report

English · [简体中文](BENCHMARK.md)

> Date: 2026-12-19 · Code: `main` (706758d plus the `/metrics` runtime gauges added with this report) · Raw data: [`bench/results/2026-12-19/`](../bench/results/2026-12-19/) · Tooling: [`bench/`](../bench/)
>
> Update 2026-12-20: fetches now reuse the encoded response per release. The fetch scenario was re-run before and after the change, see [3.3](#33-after-caching-responses-per-release-2026-12-20); raw data in [`bench/results/2026-12-20/`](../bench/results/2026-12-20/). The push, memory and publish paths did not change and their numbers are still from 12-19.

This report answers one question: is Dbollo, written in Go, fast enough, and where are its bottlenecks? Every number comes from the load generator in this repository, and `bench/run.sh` reproduces them on any Linux machine.

## 1. Summary

All single-replica numbers below were measured with **Dbollo limited to 2 CPU cores** (pinned with `taskset`; the load generator and the database used the other 2 cores).

| Metric | Result |
| --- | --- |
| 10,000 SSE connections, one publish reaching every subscriber | p50 47–72 ms, p99 83–113 ms (SQLite / PostgreSQL / MySQL) |
| 15,000 SSE connections (SQLite) | p50 80 ms, p99 131 ms |
| Memory per connection | about 37–44 KB; 0.4–0.46 GB for 10,000 connections |
| CPU with 10,000 idle connections | 0.01–0.02 cores |
| Go GC pauses | max 1.6–2.9 ms, mean about 0.2 ms |
| Config fetches (50 keys, 32 concurrent) | 12-19: 23,000–29,000 req/s, p99 about 5 ms; 31,000–38,000 req/s with ETag (304). 12-20 with the response cache (a slightly faster machine): 58,000–71,000 req/s, p99 2.4–2.7 ms, with Dbollo using only 1.2–1.3 cores; the load generator is now the limit (see [3.3](#33-after-caching-responses-per-release-2026-12-20)) |
| Publish throughput | SQLite about 700–780/s, PostgreSQL about 700/s, MySQL 150–300/s |
| Cross-replica push | replica that took the publish p50 8–24 ms; other replicas p50 50–96 ms (bounded by the 100 ms event poll) |

Takeaways:

1. **There is a lot of headroom for a config center's real load.** 10,000 app instances each polling every 5 minutes is about 33 req/s; 2 cores serve over 27,000. 10,000 open connections take 0.4 GB and almost no CPU when idle.
2. **Push latency grows linearly with subscribers**, about 4–7 ms per 1,000 subscribers on 2 cores, because the CPU writes to each connection in turn. More cores or more replicas split that work; the language does not change it.
3. **The tens of milliseconds across replicas come from the design**: each replica reads the event table every 100 ms. Any language would wait the same. Lowering `DBOLLO_EVENT_POLL` or moving to database notifications would change it.
4. **Go's GC is not a problem**: with 15,000 connections and a 0.4 GB heap the longest pause was 1.6 ms.
5. **The real optimization target is Dbollo's own code, not the language.** On the same machine, a bare Go `net/http` server returning the same bytes answers about 57,000 requests per core per second; Dbollo answers about 15,000. CPU profiling shows the gap is Dbollo re-merging and re-encoding the configuration on every fetch (section 3.2). Since 12-20 the encoded response is cached per release: server CPU per fetch went from about 60 µs to about 17–21 µs, level with the bare `net/http` server's 17 µs (section 3.3).

## 2. Environment and method

| Item | Value |
| --- | --- |
| Machine | cloud VM, 4 vCPU (Intel Xeon @ 2.10GHz), 15 GB RAM, Ubuntu 24.04, kernel 6.18 |
| Go | 1.27.5 |
| Databases | PostgreSQL 17 (`postgres:17-alpine`) and MySQL 8.4 (`mysql:8.4`) in Docker, host network, default settings |
| Network | loopback only: no real network latency, no TLS, no load balancer |
| Open files | hard limit 20,000, so at most 15,000 connections per process |

Every replica is its own `dbollo` process; the load generator is a separate process that only uses the public HTTP API.

- **One replica** (SQLite / PostgreSQL / MySQL): `dbollo` pinned to CPUs 0–1, load generator and database container on CPUs 2–3.
- **Three replicas** (PostgreSQL / MySQL): three `dbollo` processes, the database and the load generator share all 4 CPUs unpinned. This validates multi-replica behaviour and cross-replica latency; it **cannot show throughput scaling** with replicas.

Scenarios:

- **Fetch**: `GET /v1/configs/bench/DEV/default/application`, 50 keys (about 2.8 KB), 32 and 256 concurrent clients, 10 s each, with and without ETag, after a 1 s warm-up.
- **Publish**: each worker edits one key in its own namespace and publishes it; 1 and 8 workers, 10 s each.
- **Push**: SSE connections opened in steps of 1,000 → 5,000 → 10,000 (15,000 on SQLite). At each step: 45 s idle (covering the 20 s heartbeat) to measure CPU, read memory and goroutines, then 5 publishes 1 s apart.

**Push latency** runs from the moment the load generator calls the publish API to the moment it reads the `change` event on each subscription. It includes the publish call itself (database commit), the server writing every connection, and the load generator (2 cores) parsing 10,000 streams. "p99 (median round)" is the median of the 5 rounds' p99, a typical publish; "p99 (all)" pools all deliveries and is pulled up by any slow round.

Memory, goroutines and GC come from the `/metrics` gauges added with this report (`go_goroutines`, `go_memstats_heap_inuse_bytes`, `go_gc_*`); RSS and CPU from `/proc/<pid>`.

## 3. Config fetches

| Deployment | Conc. | Status | req/s | p50 | p99 | p99.9 | Server CPU (cores) |
| --- | --- | --- | --- | --- | --- | --- | --- |
| SQLite, 1 node | 32 | 200 | 26,923 | 0.84 ms | 4.65 ms | 6.61 ms | 1.82 |
| SQLite, 1 node | 32 | 304 | 34,500 | 0.63 ms | 3.78 ms | 5.46 ms | 1.72 |
| SQLite, 1 node | 256 | 200 | 29,370 | 8.23 ms | 28.89 ms | 44.55 ms | 1.91 |
| SQLite, 1 node | 256 | 304 | 43,879 | 5.07 ms | 20.78 ms | 30.16 ms | 1.83 |
| PostgreSQL 17, 1 replica | 32 | 200 | 28,864 | 0.75 ms | 4.76 ms | 7.84 ms | 1.81 |
| PostgreSQL 17, 1 replica | 256 | 304 | 43,726 | 5.16 ms | 19.22 ms | 30.61 ms | 1.80 |
| MySQL 8.4, 1 replica | 32 | 200 | 23,151 | 0.97 ms | 5.46 ms | 7.70 ms | 1.79 |
| MySQL 8.4, 1 replica | 256 | 304 | 42,376 | 5.21 ms | 21.26 ms | 30.25 ms | 1.84 |
| PostgreSQL 17, 3 replicas | 256 | 200 | 31,030 | 5.39 ms | 33.22 ms | 45.50 ms | 0.85 / 0.84 / 0.86 |
| MySQL 8.4, 3 replicas | 256 | 200 | 30,279 | 6.03 ms | 32.22 ms | 43.48 ms | 0.87 / 0.86 / 0.89 |
| **Bare net/http baseline** | 32 | 200 | 64,119 | 0.38 ms | 2.66 ms | 5.19 ms | 1.13 |
| **Bare net/http baseline** | 32 | 304 | 67,432 | 0.36 ms | 2.42 ms | 5.01 ms | 1.11 |

All rows are in the raw JSON; `bench/summarize.py` prints the full tables.

- Fetches never touch the database, so the three storage engines perform the same within noise.
- With one replica the server uses nearly both of its cores: about **15,000 fetches per core per second** (200) or 20,000 (304).
- Three replicas on one machine got only about 2.5 cores between them, so total throughput did not grow.

### 3.2 Where the time goes

The baseline is [`bench/baseline`](../bench/baseline/main.go): a Go server that returns a real Dbollo fetch response as fixed bytes and does nothing else. The 2-core load generator limited it to 1.1 server cores, which works out to about **57,000 requests per core per second**, or about 18 µs of CPU per request against Dbollo's 68 µs (50 µs for 304).

A CPU profile of Dbollo's fetch handler puts nearly all of Dbollo's own time in two places:

- **Merging layers** (`core.(*Service).content`): every request rebuilds a fresh map from the public and app layers, sorts it and computes a checksum. 304 requests do this before comparing the ETag.
- **JSON encoding** (`writeJSON`): every request encodes the same configuration again.

Both only change on publish. Caching the encoded response per release (and authorization) removes most of that cost. A Rust rewrite that still re-merged and re-encoded per request would pay the same kind of cost.

### 3.3 After caching responses per release (2026-12-20)

**What changed**: the fetch endpoints (`/v1/configs/...` and `.../raw`) no longer merge, decrypt and encode on every request. The encoded response, the raw rendering and the ETag are kept on the namespace's in-memory cache entry, keyed by everything that shapes the response: the release id, version and serving cluster (including the fallback to `default`) of the app layer and of the public layer, whether the client matched a gray release, the format, the associated public namespace, and whether the client holds a valid token (which decides whether secrets are decrypted or redacted). Releases are never modified once written and the master key is fixed for the life of the process, so equal keys give byte-identical responses.

**When it is dropped**: the responses live on the namespace's cache entry, so anything that invalidates that entry drops them too: publish, rollback, starting, changing, promoting or aborting a gray release, association changes, and so on. Other replicas drop it when they read the change from the event table, and in cluster mode the whole entry is re-read every 30 seconds. Changes that do not touch this entry, such as a publish on the `default` cluster it falls back to or on the public layer, change a release id inside the key, so they never hit an old response. Each namespace keeps at most 64 responses. Instance tracking, the fetch counter and gray hit counts still run on every request.

**Setup**: the same kind of cloud VM as on 12-19 (4 vCPU, this time Intel Xeon @ 2.30GHz, slightly faster than 2.10GHz), so both versions were measured again on this machine and should not be compared with the 12-19 tables directly. There is no Docker on this machine; PostgreSQL is 16.16 installed on the host with default settings. Only the fetch scenario was run, with the same parameters (50 keys, 10 seconds).

**Dbollo on 2 cores** (pinned to CPUs 0–1, load generator on CPUs 2–3):

| Deployment | Conc. | Status | req/s before | req/s after | p99 before | p99 after | Server CPU before → after (cores) | CPU per request before → after |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| SQLite, 1 node | 32 | 200 | 29,456 | 58,492 | 4.11 ms | 2.71 ms | 1.82 → 1.22 | 62 µs → 21 µs |
| SQLite, 1 node | 32 | 304 | 39,585 | 57,736 | 3.26 ms | 2.69 ms | 1.75 → 1.20 | 44 µs → 21 µs |
| SQLite, 1 node | 256 | 200 | 30,562 | 59,194 | 28.34 ms | 13.42 ms | 1.91 → 1.30 | 62 µs → 22 µs |
| SQLite, 1 node | 256 | 304 | 50,176 | 65,750 | 18.09 ms | 12.08 ms | 1.84 → 1.24 | 37 µs → 19 µs |
| PostgreSQL 16, 1 replica | 32 | 200 | 30,113 | 65,538 | 4.84 ms | 2.69 ms | 1.76 → 1.30 | 58 µs → 20 µs |
| PostgreSQL 16, 1 replica | 32 | 304 | 38,373 | 67,153 | 4.08 ms | 2.57 ms | 1.65 → 1.23 | 43 µs → 18 µs |
| PostgreSQL 16, 1 replica | 256 | 200 | 33,771 | 67,393 | 22.77 ms | 13.23 ms | 1.90 → 1.29 | 56 µs → 19 µs |
| PostgreSQL 16, 1 replica | 256 | 304 | 47,600 | 77,421 | 18.19 ms | 11.55 ms | 1.81 → 1.37 | 38 µs → 18 µs |
| PostgreSQL 16, 3 replicas (unpinned) | 256 | 200 | 35,281 | 62,889 | 29.04 ms | 17.17 ms | 2.63 → 1.65 (total) | 75 µs → 26 µs |
| PostgreSQL 16, 3 replicas (unpinned) | 256 | 304 | 44,376 | 64,197 | 23.98 ms | 16.58 ms | 2.32 → 1.66 (total) | 52 µs → 26 µs |
| Bare net/http baseline | 32 | 200 | — | 67,148 | — | 2.22 ms | 1.12 | 17 µs |
| Bare net/http baseline | 32 | 304 | — | 68,655 | — | 2.23 ms | 1.11 | 16 µs |

"CPU per request" is server cores divided by requests per second.

- **After the change Dbollo no longer fills its 2 cores**: it uses 1.2–1.4 cores and throughput stops at 60,000–70,000 req/s, set by the 2-core load generator, exactly like the bare `net/http` baseline. The "after" req/s is the load generator's limit, not Dbollo's, so compare CPU per request.
- **CPU per request fell from about 60 µs to about 20 µs** for 200 and from about 40 µs to about 19 µs for 304, a few microseconds above bare `net/http` at 16–17 µs. What is left is HTTP handling, parsing the client's parameters and recording the instance.
- A second run of the same SQLite setup after the change gave 71,234 req/s for 200 (1.2 server cores, about 17 µs each), so the load generator itself varies by about ±10% on this machine (raw data `sqlite-run2.json`).
- With three replicas, the database and the load generator sharing 4 cores, the replicas used only 1.65 cores in total after the change; total throughput is again capped by the load generator.
- Responses before and after the change are byte-identical (compared on the same namespace).

**Dbollo on 1 core** (pinned to CPU 0, load generator on CPUs 2–3, 32 concurrent):

| Server | 200 req/s | 304 req/s | Server CPU (cores) | CPU per request (200 / 304) |
| --- | --- | --- | --- | --- |
| Before | 22,192 | 34,766 | 1.00 / 0.98 | 45 µs / 28 µs |
| After | 59,656 | 58,599 | 0.88 / 0.87 | 15 µs / 15 µs |
| Bare net/http baseline | 62,820 | 63,911 | 0.87 / 0.84 | 14 µs / 13 µs |

Before the change one core was saturated; after it, even one core is not, and the load generator is the limit again. From CPU per request, **one core now serves about 67,000 fetches per second, against about 22,000 before** (with 2 cores the cross-core overhead is higher: about 16,000 per core before, 48,000–60,000 after).

**The handler alone** (the new `go test -bench Fetch`, calling the handler directly with no network, 2 goroutines in parallel):

| | Before | After |
| --- | --- | --- |
| 200 | 24–26 µs/op, 117 allocations, 23.5 KB | 6.2–6.5 µs/op, 39 allocations, 10.6 KB |
| 304 | 16.0–16.4 µs/op, 65 allocations, 20.3 KB | 5.1–5.4 µs/op, 39 allocations, 8.2 KB |

Reproduce:

```bash
cd server && go test -run '^$' -bench Fetch -benchmem ./internal/httpapi/
bench/run.sh sqlite          # or just fetches: dbollo-bench -run pull, see bench/README.md
```

## 4. Long-lived connections and push

### 4.1 One replica (Dbollo on 2 cores)

| Deployment | Connections | Push p50 | p99 (median round) | p99 (all) | Server RSS | Goroutines | Idle CPU | Max GC pause |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| SQLite | 1,000 | 7.4 ms | 11.1 ms | 13.0 ms | 62 MB | 2,016 | 0.00 | 1.6 ms |
| SQLite | 5,000 | 26.9 ms | 43.7 ms | 115.6 ms | 196 MB | 10,016 | 0.01 | 1.6 ms |
| SQLite | 10,000 | 47.4 ms | 82.9 ms | 89.3 ms | 392 MB | 20,016 | 0.01 | 1.6 ms |
| SQLite | 15,000 | 80.4 ms | 131.0 ms | 269.9 ms | 574 MB | 30,016 | 0.02 | 1.6 ms |
| PostgreSQL 17 | 1,000 | 11.5 ms | 15.8 ms | 17.0 ms | 73 MB | 2,021 | 0.01 | 2.4 ms |
| PostgreSQL 17 | 5,000 | 37.8 ms | 57.9 ms | 59.5 ms | 253 MB | 10,021 | 0.02 | 2.4 ms |
| PostgreSQL 17 | 10,000 | 71.5 ms | 112.7 ms | 114.6 ms | 461 MB | 20,021 | 0.02 | 2.4 ms |
| MySQL 8.4 | 1,000 | 16.7 ms | 21.4 ms | 26.4 ms | 69 MB | 2,037 | 0.01 | 2.9 ms |
| MySQL 8.4 | 5,000 | 44.4 ms | 61.4 ms | 68.6 ms | 233 MB | 10,037 | 0.01 | 2.9 ms |
| MySQL 8.4 | 10,000 | 66.8 ms | 108.8 ms | 118.1 ms | 454 MB | 20,037 | 0.02 | 2.9 ms |

- **Latency** grows linearly, about 4–7 ms per 1,000 subscribers on 2 cores. PostgreSQL and MySQL add the commit time of the publish call.
- **15,000 on SQLite**: one slow round (its publish call alone took 222 ms) pushed "p99 (all)" to 270 ms; the other four rounds had p99 of 127–135 ms. Two cores are close to saturation here.
- **Memory**: about 37–44 KB per connection (increment from 1,000 to 10,000). About 25–35 KB of that is Go heap (HTTP read/write buffers and subscription state), the rest goroutine stacks. Each connection uses 2 goroutines.
- **Idle CPU**: 0.01–0.02 cores for 10,000 connections with a 20 s heartbeat.
- **GC**: max pause 1.6–2.9 ms, mean 0.17–0.18 ms; pauses did not grow with a 0.4 GB heap.
- **Connecting**: 4,000–5,000 new connections per step took 0.3–0.5 s.

### 4.2 Three replicas and cross-replica push

Subscribers are spread evenly; every publish goes to replica 1, so replicas 2 and 3 learn about it from the database event table.

| Deployment | Connections | Replica 1 (publish) p50 / p99 | Replica 2 | Replica 3 |
| --- | --- | --- | --- | --- |
| PostgreSQL 17 | 1,000 | 7.8 / 12.3 ms | 96.3 / 111.6 ms | 19.0 / 35.7 ms |
| PostgreSQL 17 | 5,000 | 15.5 / 26.1 ms | 86.6 / 110.4 ms | 84.0 / 116.7 ms |
| PostgreSQL 17 | 10,000 | 22.4 / 34.2 ms | 50.6 / 73.7 ms | 77.1 / 101.3 ms |
| MySQL 8.4 | 1,000 | 8.3 / 10.4 ms | 74.0 / 76.0 ms | 94.5 / 96.4 ms |
| MySQL 8.4 | 5,000 | 15.2 / 32.3 ms | 66.8 / 80.6 ms | 87.3 / 93.7 ms |
| MySQL 8.4 | 10,000 | 24.4 / 53.6 ms | 63.7 / 115.7 ms | 82.3 / 118.4 ms |

- Subscribers on the publishing replica are as fast as on a single node.
- Other replicas wait 0–100 ms for their next event poll (`DBOLLO_EVENT_POLL`, default 100 ms), so their p99 sits between 74 and 118 ms. **That is the poll interval, not compute speed.**
- Total RSS for 10,000 connections over three replicas: 549 MB (PostgreSQL) and 511 MB (MySQL). Max GC pauses were 10–14 ms here (mean about 1.9 ms) because three replicas, the database and the load generator oversubscribed 4 cores; the pinned single-replica figures are closer to a dedicated machine.

## 5. Publish

| Deployment | Workers | Publishes/s | Publish p50 | Publish p99 | Edit+publish p99 | Errors |
| --- | --- | --- | --- | --- | --- | --- |
| SQLite, 1 node | 1 | 781 | 0.7 ms | 1.9 ms | 5.7 ms | 0 |
| SQLite, 1 node | 8 | 711 | 3.4 ms | 48.4 ms | 69.9 ms | 0 |
| PostgreSQL 17, 1 replica | 1 | 267 | 2.4 ms | 4.5 ms | 6.6 ms | 0 |
| PostgreSQL 17, 1 replica | 8 | 706 | 9.3 ms | 15.5 ms | 18.0 ms | 0 |
| PostgreSQL 17, 3 replicas | 8 | 629 | 10.5 ms | 17.4 ms | 19.9 ms | 0 |
| MySQL 8.4, 1 replica | 1 | 144 | 4.3 ms | 8.6 ms | 12.0 ms | 0 |
| MySQL 8.4, 1 replica | 8 | 200 | 32.4 ms | 68.1 ms | 79.0 ms | 0 |
| MySQL 8.4, 3 replicas | 8 | 300 | 21.9 ms | 37.4 ms | 42.6 ms | 0 |

Publishing is bound by database commits: server CPU was 0.35–0.9 cores on PostgreSQL and MySQL. SQLite writes happen inside the Dbollo process with a single writer, which caps it at 700–780/s. With several replicas writes are serialized in the database by design, so three replicas do not publish faster than one. Real config centers publish a few times a minute.

## 6. On "Go is too slow, rewrite it in Rust"

| Bottleneck | Measured | Would Rust help? |
| --- | --- | --- |
| Cross-replica wait | 0–100 ms, set by the event poll interval | No. Change the interval or use database notifications |
| Publish throughput | database commit; server CPU far from busy | No |
| Fetch CPU | on 12-19 about 4× a bare HTTP server, from re-merging and re-encoding per request; since 12-20 about 20 µs per fetch with the response cache, level with the bare server's 17 µs | Already solved in Go; a rewrite could only save the remaining few microseconds |
| Push fan-out | 4–7 ms per 1,000 subscribers on 2 cores | Not measured. The main cost is one syscall per connection, which a rewrite keeps; more cores or replicas help directly |
| Memory per connection | 37–44 KB; 0.4–0.46 GB for 10,000 | **Yes.** This is where Rust would most likely help (async runtimes usually have a much smaller per-connection footprint; not measured here). Smaller connection buffers would also reduce it in Go |
| GC pauses | max 1.6–2.9 ms | Would disappear, with no noticeable effect on config push |

For reference, etcd and Consul are written in Go, Apollo and Nacos in Java, and all run at large scale. Apollo scans its database for new releases once per second by default.

## 7. Not tested and limitations

- One machine, loopback network: no real network round trips, TLS or load balancer.
- Three replicas only validated behaviour and cross-replica latency; throughput scaling across machines was not measured.
- At most 15,000 connections because of the 20,000 open-files hard limit. At about 40 KB each, 100,000 connections would need about 4 GB, and fan-out CPU grows with them; spread them over replicas.
- The 12-20 cache change only re-ran fetches: the push, memory and publish paths did not change and were not re-measured. 12-20 used a slightly faster machine, PostgreSQL 16.16 on the host instead of 17 in Docker, and no MySQL.
- Only SSE was tested: long polling, the SDKs, gray-release matching, public namespace merging, secret decryption and token-authenticated requests were not benchmarked separately.
- One 50-key namespace per subscriber; larger configurations are slower to fetch and push.
- PostgreSQL and MySQL ran with Docker defaults, untuned.
- Each setup ran once. Cloud VMs are noisy, so tables give both the median round and the pooled figure.
- No other config center was measured in the same environment.

## 8. Reproduce

```bash
git clone https://github.com/Chenfyuan/dbollo && cd dbollo
bench/run.sh                                       # sqlite pg1 pg3 mysql1 mysql3 (needs Docker)
WATCHERS=1000,5000,10000,15000 bench/run.sh sqlite
bench/run.sh baseline                              # bare net/http baseline
python3 bench/summarize.py bench/results/<date>    # prints this report's tables
```

Requires Go 1.26+, Docker, `taskset` and an open-files limit of at least the largest connection count plus 1,000. See [bench/README.md](../bench/README.md). The load generator also works against any deployment, but it creates a test app, so do not point it at production.

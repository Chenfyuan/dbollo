#!/usr/bin/env python3
"""Print the tables of docs/BENCHMARK.md from a bench/results/<date>/ folder.

    python3 bench/summarize.py bench/results/2026-12-19
"""
import json
import pathlib
import sys

ORDER = ["sqlite", "pg1", "pg3", "mysql1", "mysql3", "baseline"]
NAMES = {
    "sqlite": "SQLite 单机",
    "pg1": "PostgreSQL 17 单副本",
    "pg3": "PostgreSQL 17 三副本",
    "mysql1": "MySQL 8.4 单副本",
    "mysql3": "MySQL 8.4 三副本",
    "baseline": "裸 net/http 对照",
}


def load(folder):
    out = {}
    for p in pathlib.Path(folder).glob("*.json"):
        out[p.stem] = json.loads(p.read_text())
    return [(k, out[k]) for k in ORDER if k in out]


def n(x):
    return f"{x:,.0f}"


def main(folder):
    runs = load(folder)

    print("## pull\n")
    print("| 部署 | 并发 | ETag | 次/秒 | P50 | P99 | P99.9 | 服务端 CPU（核） |")
    print("| --- | --- | --- | --- | --- | --- | --- | --- |")
    for k, r in runs:
        for p in r.get("pull", []):
            lat = p["latency"]
            cpu = " / ".join(f"{c:.2f}" for c in p.get("serverCpuCores", []))
            print(f"| {NAMES[k]} | {p['concurrency']} | {'304' if p['etag'] else '200'} | {n(p['perSecond'])} "
                  f"| {lat['p50Ms']:.2f} ms | {lat['p99Ms']:.2f} ms | {lat['p999Ms']:.2f} ms | {cpu} |")

    print("\n## publish\n")
    print("| 部署 | 并发 | 发布/秒 | 发布接口 P50 | P99 | 修改+发布 P99 | 错误 |")
    print("| --- | --- | --- | --- | --- | --- | --- |")
    for k, r in runs:
        for p in r.get("publish", []):
            print(f"| {NAMES[k]} | {p['concurrency']} | {p['perSecond']:.0f} | {p['publishLatency']['p50Ms']:.1f} ms "
                  f"| {p['publishLatency']['p99Ms']:.1f} ms | {p['editAndPublishLatency']['p99Ms']:.1f} ms | {p['errors']} |")

    print("\n## watch\n")
    print("| 部署 | 连接数 | 推送 P50 | P99（各轮中位） | P99（全部） | 服务端 RSS（合计） | 每连接 | goroutine（合计） | 空闲 CPU（核，合计） | GC 最长停顿 |")
    print("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |")
    for k, r in runs:
        for s in r.get("watch", []):
            a = s["all"]
            rss = sum(x.get("rssMb", 0) for x in s["servers"])
            gor = sum(x["goroutines"] for x in s["servers"])
            idle = sum(s.get("idleCpuCores", []))
            gc = max(x["gcPauseMaxRecentMs"] for x in s["servers"])
            per = rss * 1024 / s["watchers"]
            p99s = sorted(x["p99Ms"] for x in s["rounds"])
            mid = p99s[len(p99s) // 2]
            print(f"| {NAMES[k]} | {n(s['watchers'])} | {a['p50Ms']:.1f} ms | {mid:.1f} ms | {a['p99Ms']:.1f} ms "
                  f"| {rss:.0f} MB | {per:.0f} KB | {n(gor)} | {idle:.2f} | {gc:.1f} ms |")

    print("\n## watch per replica (publish on replica 1)\n")
    print("| 部署 | 连接数 | 副本 1 P50 / P99 | 副本 2 P50 / P99 | 副本 3 P50 / P99 |")
    print("| --- | --- | --- | --- | --- |")
    for k, r in runs:
        for s in r.get("watch", []):
            if not s.get("perReplica"):
                continue
            cells = " | ".join(f"{x['p50Ms']:.1f} / {x['p99Ms']:.1f} ms" for x in s["perReplica"])
            print(f"| {NAMES[k]} | {n(s['watchers'])} | {cells} |")


if __name__ == "__main__":
    main(sys.argv[1] if len(sys.argv) > 1 else "bench/results")

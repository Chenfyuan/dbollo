# Dbollo deployment test report

English · [简体中文](DEPLOY-TEST.md)

> Test date: 2026-12-20 · Code: `main` (ee33885) plus the fixes in this change · Tool: [`deploy/soak/`](../deploy/soak/)

This report answers one question: do the repository's Dockerfile and three-replica Kubernetes manifest work as shipped, and what happens to clients when replicas restart, get killed, hang or are rolled. Before this, only the docker-compose three-replica example had been run; the Dockerfile and the Kubernetes manifest had not.

## 1. Summary

| Scenario | Result |
| --- | --- |
| Build with the repository Dockerfile | Works. The image is 38 MB (11 MB compressed), runs as non-root uid 10001 and has a health check |
| Docker, restart the container while publishing | The client reconnected after 1 second and all 30 publishes reached it; after removing the container and recreating it on the same volume, apps and configs were still there |
| Kubernetes manifest as shipped, three replicas + PostgreSQL | Came up first time. With 3 replicas starting at once, tables and the admin user were created only once |
| Cross-replica push (publish on A, client on B) | 50–60 ms on average, about 105 ms at most |
| Delete the client's Pod, SIGKILL its process, delete the leader | The client reconnected after 1 second every time; none of 100 publishes failed or went unpushed |
| Rolling update | Before the fix: 1 of 222 publishes failed and the client took 3 seconds to reconnect. After: two rolling updates in a row, 0 of 293 publishes failed, and the client reconnected after 1 second each time |
| A replica hangs (process frozen, connection stays open) | Before the fix: the Go SDK stayed on the frozen replica and received no pushes until the liveness probe restarted the Pod about 60 seconds later; if the node lost its network so that kubelet could not help, it would have stayed stuck. After: the SDK moves to another replica once the stream has been silent for 70 seconds |
| docker-compose, restart the three replicas one by one | 0 of 126 publishes failed; the client ended up matching the server |

In every scenario, the client's config at the end matched the server's latest release.

## 2. Problems found and fixed

1. **Rolling updates dropped requests.** On SIGTERM a replica cancelled every request and exited at once, while Kubernetes takes a moment to remove it from the Service, so requests sent in that window were refused or cut off. One publish request got EOF, and a reconnecting client hit `connection refused`.
   A replica now shuts down in three steps on SIGTERM: `/healthz` answers 503 and new watch and long-poll requests are refused with 503 (clients go to another replica), while everything else is still served for `DBOLLO_SHUTDOWN_DELAY` (5 seconds in the Kubernetes manifest); then the open streams are closed; then in-flight requests finish before exit. The delay defaults to 0, so a single server and docker-compose behave as before, except that in-flight requests are no longer cut off.
2. **The Go SDK could hang on a frozen replica.** The Java, Python and Node.js SDKs reconnect when the event stream has been silent for 70 seconds; the Go SDK had no such timeout. It now has `Options.IdleTimeout` (default 70 seconds; the server sends a heartbeat every 20 seconds), which also covers waiting for the response headers.
3. **The Kubernetes manifest could not set the admin password.** The Secret can now hold an optional `admin-password`; without it the password is still `admin123`. `terminationGracePeriodSeconds` went from 15 to 20 seconds to leave room for the shutdown delay.
4. **A misleading startup log.** With `DBOLLO_ADMIN_PASSWORD` set, the log still said to set `DBOLLO_ADMIN_PASSWORD` to choose the password. It now says which password was used.

New tests: `internal/httpapi/drain_test.go` (how `/healthz`, new streams, open streams and long polls behave during shutdown) and the idle-timeout and heartbeat tests in `sdk/dbollo/backoff_test.go`. All Go tests pass with the race detector on SQLite and PostgreSQL 17.

## 3. Environment

- One cloud Linux VM with 4 cores and 15 GB of memory, Docker 29.10.
- Kubernetes: k3s v1.34.1, **single node**, Docker as the container runtime, flannel networking, local-path storage. The plan was kind, but this VM uses cgroup v1 and does not allow containers inside containers, so kind could not start; k3s ran directly on the host instead. The VM also does not allow a negative oom_score_adj, so runc was wrapped to turn negative values into 0 for the test. That only changes which process the kernel kills first under memory pressure and does not affect these results.
- PostgreSQL 17 (a one-replica StatefulSet in the cluster).
- Image: built from the repository Dockerfile. Outbound traffic from this VM goes through a proxy that re-signs TLS, so the proxy's CA certificate was added to the two build stages; the final runtime layers are exactly those of the repository Dockerfile.
- Client: the Go SDK, connecting through the Service ClusterIP (kube-proxy picks a replica at random).

## 4. Method

[`deploy/soak`](../deploy/soak/) is a small program that signs in as admin, publishes `probe.value` in env DEV at a fixed interval, subscribes with the Go SDK, and records how long each publish took to reach the client and when the client disconnected and reconnected. At the end it compares the client's value with the server's.

```bash
cd deploy/soak
# cross-replica push: publish on A, client on B
go run . -admin http://10.42.0.5:8080 -watch http://10.42.0.6:8080 -dur 20s -every 1s soak
# keep publishing through the Service while killing Pods or rolling in another terminal
go run . -admin http://SERVICE_IP:8080 -dur 90s -every 300ms soak
```

What each scenario did:

| Scenario | Action |
| --- | --- |
| Docker restart | `docker restart -t 15 dbollo`; then `docker rm` and `docker run` on the same volume |
| Delete Pod | Find the replica holding the stream with `GET /api/cluster`, `kubectl delete pod --grace-period=0 --force`; 18 seconds later delete the current leader |
| Process killed | `docker kill -s KILL` on the container of the client's replica |
| Replica hangs | `docker pause` on the container of the client's replica, unpaused about 100 seconds later; the retest after the fix temporarily removed the liveness probe, to stand in for a node that lost its network so kubelet cannot restart the Pod |
| Rolling update | `kubectl rollout restart deploy/dbollo`, publishing every 300 ms |

## 5. Results

### 5.1 Docker

```
Image: 37.8 MB (10.8 MB compressed)  User: uid=10001(dbollo)  Health check: healthy
Restart while publishing: 30 publishes, 30 pushed, 17 ms average, 435 ms max; client reconnected 1.005 s after the drop
Recreate on the same volume: apps and configs still there, release numbers continue from before
```

### 5.2 Kubernetes

| Scenario | Publishes | Failed | Client reconnect | Push avg / max | Consistent at end |
| --- | --- | --- | --- | --- | --- |
| Cross-replica (every 1 s) | 20 | 0 | no drop | 60 ms / 106 ms | yes |
| Cross-replica (every 0.5 s) | 19 | 0 | no drop | 52 ms / 105 ms | yes |
| Delete client's Pod + delete leader | 60 | 0 | 1.005 s | 41 ms / 535 ms | yes |
| SIGKILL client's replica | 40 | 0 | 1.004 s | 33 ms / 520 ms | yes |
| Rolling update (before fix) | 222 | 1 | 2.965 s (first try hit connection refused) | 74 ms / 2.3 s | yes |
| Two rolling updates (after fix) | 293 | 0 | 1.006 s, 1.007 s | 58 ms / 145 ms | yes |
| Replica hangs (before fix, with liveness probe) | 45 | 1 | stuck 56 s, until the liveness probe restarted the Pod | 21 not pushed in time | yes (after the restart) |
| Replica hangs (after fix, no liveness probe) | 45 | 2 | moved to another replica after 70 s of silence | 22 not pushed in time | yes |

Notes:

- Publishes made during the one-second reconnect are not pushed one by one; the client gets the latest release when it reconnects. That is by design, and its final value is right.
- The publishes that failed while a replica was frozen were requests the Service still sent to the frozen Pod before removing it (the readiness probe runs every 5 seconds and needs 3 failures).
- With a frozen replica the client waits up to 70 seconds before moving. A smaller `IdleTimeout` reacts faster, but keep it above twice the server's 20-second heartbeat.

### 5.3 docker-compose

```
Restart the 3 replicas one after another (4 s apart), publishing every 300 ms: 126 publishes, 0 failed, client matched the server at the end
```

## 6. Not tested

This was a simulation on one machine. These need a real environment:

- **Multiple nodes**: all Pods ran on one node, so `topologySpreadConstraints` had no effect, and cross-node networking, node failure and node drains (PodDisruptionBudget) were not tested.
- **Ingress**: the ingress-nginx images could not be pulled here, so the manifest's buffering and read-timeout annotations were not verified.
- **Cloud load balancers**: no real LB was in the path, so cases like an LB closing idle connections were not tested.
- **Real storage and databases**: PostgreSQL was a single replica on local disk; failover, managed databases and MySQL were not tested.
- **Other runtimes**: k3s used the Docker runtime on cgroup v1, not containerd on cgroup v2 (the default on most new clusters).
- **Long runs**: each scenario ran for 1–2 minutes.
- **Other SDKs**: failover was tested with the Go SDK only. The Java, Python and Node.js SDKs already had an idle timeout but were not run against the cluster this time.

Before production, try it with one non-critical app on a real cluster for a week or two.

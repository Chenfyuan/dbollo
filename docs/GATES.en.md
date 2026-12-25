# Metric gate and progressive rollout

**English** · [简体中文](GATES.md)

After a gray release, someone used to watch dashboards to see whether the gray instances got worse, then decide to widen, promote or abort. 1.4 hands that job to Dbollo:

- **Metric gate**: while a gray release runs, Dbollo evaluates Prometheus queries (or Alertmanager alerts) on a schedule. Consecutive failures **abort the gray release** automatically (or pause it, if you prefer).
- **Progressive rollout**: the gray percentage is raised step by step, e.g. 1% → 10% → 50% → 100%. Each step is observed for a while and must pass the gate; the last step promotes the release.

![Metric gate and rollout](screenshots/20-metric-gate.png)

## Contents

- [Results](#results)
- [Setting it up](#setting-it-up)
- [Writing queries](#writing-queries)
- [Progressive rollout](#progressive-rollout)
- [Alerts (Alertmanager)](#alerts-alertmanager)
- [Approvals, release windows and freezes](#approvals-release-windows-and-freezes)
- [People and the rollout](#people-and-the-rollout)
- [Several replicas](#several-replicas)
- [Webhooks, audit and metrics](#webhooks-audit-and-metrics)
- [API](#api)
- [Limits](#limits)
- [Drill](#drill)

## Results

Every evaluation ends in one of three results:

| Result | When | What happens |
|--------|------|--------------|
| pass | every check is within its threshold and no alert is firing | counts towards the current step |
| fail | any check is outside its threshold, or an alert is firing | after N failures in a row (default 2) the gray is aborted, or paused if configured |
| unknown | nothing failed, but a value is missing: no data, NaN, the source is down or slow, the query is wrong | **never advances and never aborts**. If a rollout gets no answer for longer than the timeout (default 10 minutes), it pauses and waits for a person |

"Unknown" is deliberate: a monitoring outage must not roll back a good release, nor let a bad one through. Once paused, the rollout stays paused even after metrics come back, until someone clicks Resume.

## Setting it up

**1. The server's metric sources (administrator).** A gate can only query sources configured on the server. The console offers their names, never an address field, so app owners cannot make the server call an address of their choosing.

With one Prometheus:

```bash
DBOLLO_PROMETHEUS_URL=http://prometheus.monitoring:9090   # or -prometheus-url
```

For several sources or authentication, use a YAML file (`-metric-sources` / `DBOLLO_METRIC_SOURCES`):

```yaml
sources:
  - name: default
    url: http://prometheus.monitoring:9090
  - name: mimir-prod
    url: https://mimir.example.com/prometheus
    timeout: 5s                      # default 5s
    bearerTokenEnv: MIMIR_TOKEN      # read from the environment; or bearerTokenFile
    headers: {X-Scope-OrgID: prod}
  - name: vm
    url: http://victoriametrics:8428
    basicAuth: {username: dbollo, passwordEnv: VM_PASSWORD}
```

Anything that serves the Prometheus query API (`/api/v1/query`) works: Thanos, Mimir, VictoriaMetrics. Restart the server after changing sources; the log lists them as `metric gate source: …`.

**2. The gate (app owner).** Open the namespace's Gray tab; the gate of the current environment is at the bottom. A gate belongs to a **namespace in one environment** and applies to gray releases in all of its clusters.

| Setting | Default | Notes |
|---------|---------|-------|
| Checks | — | up to 10: a PromQL query, an operator (`<` `<=` `>` `>=`) and a threshold |
| Alerts | off | firing alerts of this namespace fail the gate |
| Interval | 30 s | 5 to 3600 s |
| Failures before acting | 2 | avoids aborting on a single blip |
| On failure | abort | or pause (the gray stays, a person decides) |
| Pause after no data for | 600 s | pauses a rollout only, never aborts |
| Default steps | 1, 10, 50, 100 | can be changed when starting |
| Observe per step | 300 s | |
| Passes per step | 2 | |

"Test" evaluates the settings once against the instances online now and shows each value, without touching the gray. After you save with "Enabled" on, every gray release of the namespace in that environment is watched.

Only app owners (and administrators) can change a gate: it decides what aborts or promotes a release.

## Writing queries

Each query must return **one number**: aggregate the outermost expression (`sum`, `max`, `avg`…) into one series, or return a scalar. Several series, a range vector or a syntax error give "unknown", with the reason shown in the console.

Placeholders replaced before each evaluation:

| Placeholder | Value |
|-------------|-------|
| `{{grayIDs}}` / `{{stableIDs}}` | instance ids of the gray group / of the other online instances, as a regular expression (`a\|b\|c`) for `=~` |
| `{{grayIPs}}` / `{{stableIPs}}` | the same, by IP |
| `{{app}}` `{{env}}` `{{cluster}}` `{{namespace}}` | the current app, environment, cluster and namespace |

Instance ids and IPs are what the SDKs report (the console's Instances tab), so as long as your metrics carry the same instance id (e.g. the pod name) or IP as a label, you can compare the gray group with the rest. When a group has no instances the value is `__none__`, the query has no data, and the result is unknown.

Examples:

```promql
# 5xx ratio of the gray group < 0.01
sum(rate(http_requests_total{code=~"5..", pod=~"{{grayIDs}}"}[2m]))
  / sum(rate(http_requests_total{pod=~"{{grayIDs}}"}[2m]))

# gray error ratio at most 1.5 times the rest (< 1.5)
(sum(rate(http_requests_total{code=~"5..", pod=~"{{grayIDs}}"}[5m])) / sum(rate(http_requests_total{pod=~"{{grayIDs}}"}[5m])))
  / clamp_min(sum(rate(http_requests_total{code=~"5..", pod=~"{{stableIDs}}"}[5m])) / sum(rate(http_requests_total{pod=~"{{stableIDs}}"}[5m])), 0.001)

# P99 latency of the gray group, seconds < 0.5
histogram_quantile(0.99, sum by (le) (rate(http_request_duration_seconds_bucket{pod=~"{{grayIDs}}"}[5m])))
```

Tips:

- Keep the `rate` window shorter than the observation time, or a step's evaluations still see the previous step.
- With few instances and a small first step, the gray group may be empty, so every result is unknown until the rollout pauses. Start small services at 10% or 20%, or add IPs / labels to the gray rules.
- Absolute thresholds suffer from fleet-wide swings; comparing with the other instances (the second example) is steadier.

## Progressive rollout

After a gray release, click "Start rollout" in the Gray tab; the steps and observation time can be changed for this release. Then:

1. The gray percentage is set to the first step at once (IP and label rules are kept).
2. Every passing evaluation counts. When the observation time is over, the step has at least N passes and the latest evaluation passed, the next step starts.
3. When the next step is 100 the release is promoted; the new release's author is `metric-gate` and its comment lists the steps.
4. At any time, N failures in a row abort the gray (or pause it).

You can Pause (the gate keeps watching and still aborts on failure), Resume (the step's observation starts again) or Stop the rollout (the gray stays at its percentage, the gate keeps watching).

A gray release without a rollout is still watched: it is evaluated and aborted or paused on failure, but never widened.

## Alerts (Alertmanager)

If you already have Prometheus alert rules, use them as the gate:

1. In the app settings, create a token with the "receive alerts (metric gate)" permission (scope `alerts`; limiting it to one environment is a good idea). Such a token can only call `POST /api/alerts`; the management API and the client endpoints (`/v1/*`) refuse it, so it reads no configuration.
2. Give your alert rules the labels `dbollo_env` and `dbollo_namespace` (optionally `dbollo_app`, which must match the token's app):

   ```yaml
   - alert: OrderErrorRateHigh
     expr: ...
     labels: {dbollo_env: PRO, dbollo_namespace: application}
   ```

3. Add a webhook receiver to Alertmanager:

   ```yaml
   receivers:
     - name: dbollo
       webhook_configs:
         - url: https://dbollo.example.com/api/alerts
           send_resolved: true
           http_config:
             authorization: {credentials_file: /etc/alertmanager/dbollo-token}
   ```

4. Turn on "Alerts" in the gate.

An alert counts as firing until its `endsAt` (5 minutes when it has none) or until it is resolved. Alerts can be combined with checks or used alone.

## Approvals, release windows and freezes

- **Approvals**: in a namespace that requires approval, the gray release itself is approved as usual. Starting a rollout (and resuming one) needs the right to promote by hand, i.e. app owner or administrator, because it ends in a promotion. Editors can pause and stop.
- **Release windows and freezes**: outside a window or during a freeze, the rollout neither widens nor promotes; the console says it waits, and it carries on when releases are allowed again. **Aborting is never held**, since it only goes back to the release already live. Starting a rollout also needs an open window, or an owner's emergency reason.

## People and the rollout

| Someone… | Then |
|----------|------|
| edits the gray rules | the rollout pauses so the next step does not overwrite them; Resume when ready |
| promotes or aborts the gray, or publishes with "end gray" | the gate's watch and the rollout end |
| publishes a new gray release | the old watch ends; the gate starts over on the new content |
| disables the gate | a rollout pauses; a plain watch ends |

## Several replicas

The leader evaluates gates (like scheduled releases); all state is in the database, so a new leader carries on. Every transition (a step, a promotion, an abort, a pause) is one write transaction that checks the rollout's revision and the gray release itself, so it happens once even if two replicas briefly both act as leader. A slow metric source never delays scheduled releases: they run in separate loops.

## Webhooks, audit and metrics

New webhook events (`message` explains what happened, `percent` is the gray percentage at the time):

| Event | When |
|-------|------|
| `release.gate-fail` | the gate failed and aborted or paused the gray |
| `release.rollout-start` / `-step` / `-done` | rollout started / one step / promoted |
| `release.rollout-paused` / `-resumed` / `-stopped` | paused (by a person, for lack of data, or gate disabled) / resumed / stopped |

Aborts and promotions also send the usual `release.abort` and `release.promote`.

In the audit log, the gate acts as `metric-gate`: `gate.abort`, `rollout.step`, `gray.promote`, `rollout.pause`. People's actions are `gate.update`, `rollout.start`, `rollout.pause`, `rollout.resume`, `rollout.stop`.

`/metrics` adds `dbollo_gate_evaluations_total{result="pass|fail|unknown"}` and `dbollo_gate_aborts_total`. A steadily growing `result="unknown"` usually means a metric source is in trouble.

## API

Under `/api/apps/{app}/envs/{env}/clusters/{cluster}/namespaces/{ns}`; Open API tokens work too (changing a gate needs an owner; an `openapi:write` token acts as an editor and cannot):

| Method and path | |
|-----------------|-|
| `GET  .../rollout` | gate settings, sources, the current (or last) watch and its last 30 evaluations |
| `PUT  .../metric-gate` | save the gate |
| `POST .../metric-gate/test` | evaluate the body's settings once, without saving or acting |
| `POST .../rollout` | start a rollout; optional `steps`, `observe`, `minPasses`, and `emergency` / `emergencyReason` outside a window |
| `POST .../rollout/pause` / `resume` / `stop` | pause / resume / stop |
| `POST /api/alerts` | Alertmanager webhook, with an `alerts` token |

## Limits

- Gates are per namespace and environment, not per cluster; use `{{cluster}}` in queries to tell clusters apart.
- One metric source per gate.
- The gate trusts the query result; instance ids and IPs in the placeholders come from the SDKs and must match your metric labels.
- Export / import (`dbollo export` / `import`) does not include gates yet.
- 2.0's effect-based gray release adds SDK-reported quality, cost and latency as another metric source for the same gate; see the [roadmap](ROADMAP.en.md).

## Drill

Run with two replicas on PostgreSQL, a local Prometheus 3.5, Alertmanager 0.28 and a demo service simulating 30 instances (gray error ratio < 5%, evaluated every 5 s, abort after 2 failures, steps 10/30/60/100, 20 s per step):

| Scenario | Result |
|----------|--------|
| healthy release | 10% → 30% → 60% → promoted in about 65 s; all 30 instances got it |
| new release fails 30% of gray requests | aborted at the second failing evaluation, about 10 s after start; gray instances back on the live release |
| Prometheus stopped mid-rollout | "unknown" throughout, paused after 30 s; 30 more seconds down changed nothing; after Prometheus returned it stayed paused until resumed by hand, then reached 100% |
| leader killed with `kill -9` mid-rollout | the other replica became leader about 11 s later and finished the rollout; exactly one promotion |
| alerts only | a Prometheus alert went through Alertmanager to `/api/alerts`; the gray was aborted about 8 s later |

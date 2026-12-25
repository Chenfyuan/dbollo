# 指标门禁与自动灰度

[English](GATES.en.md)

灰度发布之后，过去要有人盯着监控，看灰度实例的错误率、延迟有没有变坏，再决定扩大比例、全量还是撤销。1.4 把这件事交给大菠萝：

- **指标门禁**：灰度期间按 Prometheus 指标（或 Alertmanager 告警）定时判定。连续判定失败就**自动撤销灰度**（或暂停，可选）。
- **自动放量**：按步长自动扩大灰度比例，比如 1% → 10% → 50% → 100%。每一步观察一段时间、判定通过才进入下一步，最后一步自动全量。

![指标门禁和自动放量](screenshots/20-metric-gate.png)

## 目录

- [判定规则](#判定规则)
- [第一次配置](#第一次配置)
- [写查询](#写查询)
- [自动放量](#自动放量)
- [告警判定（Alertmanager）](#告警判定alertmanager)
- [和审批、发布窗口、冻结的关系](#和审批发布窗口冻结的关系)
- [人工操作和自动放量](#人工操作和自动放量)
- [多副本](#多副本)
- [Webhook、审计和监控指标](#webhook审计和监控指标)
- [接口](#接口)
- [限制](#限制)
- [演练](#演练)

## 判定规则

每次判定的结果是三种之一：

| 结果 | 条件 | 会做什么 |
|------|------|----------|
| 通过 | 每条检查都在阈值内，且没有正在触发的告警 | 自动放量时计入本步的通过次数 |
| 失败 | 任意一条检查超出阈值，或者有告警正在触发 | 连续失败达到设定次数（默认 2 次）时撤销灰度，或按设置暂停 |
| 不确定 | 没有检查失败，但有值拿不到：查询没有数据、值是 NaN、指标来源连不上或超时、查询写错 | **不放量也不撤销**。自动放量时如果持续拿不到超过设定时间（默认 10 分钟），暂停并交给人判断 |

“不确定”是专门留的第三种状态：监控断了不应该把好的发布回滚掉，也不应该让坏的发布趁机全量。暂停之后即使指标恢复，也要有人点“继续”才会接着放量。

## 第一次配置

**1. 服务端配置指标来源（管理员）。** 门禁只能查询服务端配置好的来源，控制台里只能选名字，不能填地址，这样应用负责人没法让服务器去访问任意地址。

只有一个 Prometheus 时：

```bash
DBOLLO_PROMETHEUS_URL=http://prometheus.monitoring:9090   # 或 -prometheus-url
```

多个来源、或者需要认证时，用一个 YAML 文件（`-metric-sources` / `DBOLLO_METRIC_SOURCES`）：

```yaml
sources:
  - name: default
    url: http://prometheus.monitoring:9090
  - name: mimir-prod
    url: https://mimir.example.com/prometheus
    timeout: 5s                      # 默认 5 秒
    bearerTokenEnv: MIMIR_TOKEN      # 令牌从环境变量读；也可以 bearerTokenFile
    headers: {X-Scope-OrgID: prod}
  - name: vm
    url: http://victoriametrics:8428
    basicAuth: {username: dbollo, passwordEnv: VM_PASSWORD}
```

兼容 Prometheus 查询接口（`/api/v1/query`）的都能用，比如 Thanos、Mimir、VictoriaMetrics。改了来源要重启服务端。启动日志会打出 `metric gate source: …`。

**2. 应用负责人配置门禁。** 打开命名空间的「灰度」标签页，下面是“XX 环境的指标门禁”。门禁按**命名空间 + 环境**配置，对这个环境所有集群的灰度生效。

| 设置 | 默认 | 说明 |
|------|------|------|
| 指标检查 | — | 最多 10 条：一条 PromQL、比较方式（`<` `<=` `>` `>=`）和阈值 |
| 告警判定 | 关 | 打开后，这个命名空间正在触发的告警会让判定失败 |
| 评估间隔 | 30 秒 | 5 到 3600 秒 |
| 连续失败几次才动作 | 2 | 避免一次抖动就撤销 |
| 判定失败后 | 撤销灰度 | 或者暂停（灰度保持不变，等人处理） |
| 拿不到指标多久暂停 | 600 秒 | 只暂停自动放量，不撤销 |
| 默认放量步骤 | 1, 10, 50, 100 | 开启自动放量时可以改 |
| 每步观察 | 300 秒 | |
| 每步至少通过几次 | 2 | |

写好后点“试运行”，会用当前在线的实例马上算一遍，显示每条检查的值，不会动灰度。保存并打开“启用”后，以后这个命名空间在这个环境的每次灰度都会被门禁观察。

只有应用负责人（和管理员）能改门禁：它决定什么情况下会自动撤销或全量。

## 写查询

每条查询要返回**一个数**：最外层用 `sum`、`max`、`avg` 等聚合成一条序列，或者写成标量。返回多条序列、区间向量，或者语法错误时，判定是“不确定”，并在页面上显示原因。

查询里可以用这些变量，判定前会替换掉：

| 变量 | 内容 |
|------|------|
| `{{grayIDs}}` / `{{stableIDs}}` | 灰度组 / 其余在线实例的实例 ID，写成正则（`a\|b\|c`），用于 `=~` |
| `{{grayIPs}}` / `{{stableIPs}}` | 同上，按 IP |
| `{{app}}` `{{env}}` `{{cluster}}` `{{namespace}}` | 当前的应用、环境、集群、命名空间 |

实例 ID 和 IP 就是 SDK 上报的那两个值（控制台“实例”标签页里看到的），所以只要你的指标带着同样的实例 ID（比如 Pod 名）或 IP 标签，就能把灰度组和其余实例分开比较。一个组里还没有实例时，变量的值是 `__none__`，查询自然没有数据，判定为不确定。

常用写法：

```promql
# 灰度组的 5xx 比例 < 0.01
sum(rate(http_requests_total{code=~"5..", pod=~"{{grayIDs}}"}[2m]))
  / sum(rate(http_requests_total{pod=~"{{grayIDs}}"}[2m]))

# 灰度组错误率不超过其余实例的 1.5 倍（< 1.5）
(sum(rate(http_requests_total{code=~"5..", pod=~"{{grayIDs}}"}[5m])) / sum(rate(http_requests_total{pod=~"{{grayIDs}}"}[5m])))
  / clamp_min(sum(rate(http_requests_total{code=~"5..", pod=~"{{stableIDs}}"}[5m])) / sum(rate(http_requests_total{pod=~"{{stableIDs}}"}[5m])), 0.001)

# 灰度组 P99 延迟（秒）< 0.5
histogram_quantile(0.99, sum by (le) (rate(http_request_duration_seconds_bucket{pod=~"{{grayIDs}}"}[5m])))
```

几点经验：

- `rate` 的时间窗口要比每步观察时间短，否则这一步的判定里混着上一步的数据。
- 比例这么小、实例很少时，第一步可能一个实例都没命中，判定一直是“不确定”，最后暂停。实例少的服务把第一步设大一点（比如 10% 或 20%），或者在灰度规则里加 IP / 标签保证有实例。
- 绝对阈值容易被大盘波动误伤，和其余实例比（上面第二个例子）更稳。

## 自动放量

灰度发布后，在「灰度」标签页点“开始自动放量”，可以改这次的步骤和观察时间。开始后：

1. 灰度比例马上调到第一步（IP 和标签规则保留不变）。
2. 每次判定通过计一次。观察时间到了、本步至少通过 N 次、且最近一次通过时，进入下一步。
3. 下一步是 100 时直接全量发布，新版本的发布人是 `metric-gate`，发布说明里写着放量步骤。
4. 任何时候连续失败达到次数，就撤销灰度（或暂停）。

可以随时“暂停”（门禁继续观察，失败照样撤销）、“继续”（本步的观察重新计时）或“停止自动放量”（灰度停在当前比例，门禁继续观察）。

没有开自动放量的灰度也会被门禁观察：只判定、失败时撤销或暂停，不会扩大比例。

## 告警判定（Alertmanager）

已经在 Prometheus 里写好告警规则的，可以直接用告警当门禁：

1. 在应用设置里创建一个权限为“接收告警（指标门禁）”的令牌（scope `alerts`，建议限定环境）。这种令牌只能调 `POST /api/alerts`，管理接口和客户端接口（`/v1/*`）都不认它，拿它读不到配置。
2. 告警规则加上 `dbollo_env` 和 `dbollo_namespace` 标签（可选 `dbollo_app`，要和令牌的应用一致）：

   ```yaml
   - alert: OrderErrorRateHigh
     expr: ...
     labels: {dbollo_env: PRO, dbollo_namespace: application}
   ```

3. Alertmanager 加一个 webhook 接收方：

   ```yaml
   receivers:
     - name: dbollo
       webhook_configs:
         - url: https://dbollo.example.com/api/alerts
           send_resolved: true
           http_config:
             authorization: {credentials_file: /etc/alertmanager/dbollo-token}
   ```

4. 在门禁里打开“告警判定”。

告警从触发到 `endsAt` 之间（没有 `endsAt` 时 5 分钟内）都算正在触发，收到 resolved 就清掉。告警判定可以和指标检查一起用，也可以单独用。

## 和审批、发布窗口、冻结的关系

- **审批**：发布需要审批的命名空间，灰度那次发布照常走审批。开启自动放量（以及暂停后继续）要有手动全量的权限，也就是应用负责人或管理员，因为它最后会自动全量。编辑者可以暂停和停止。
- **发布窗口和冻结**：窗口外和冻结期间不会放量也不会全量，到点后页面显示“等允许发布时再继续”，开放后自动接着走。**撤销不受限制**，因为撤销只是回到已经在线上的版本。开始自动放量本身也要在窗口内，或者负责人填写原因紧急开启。

## 人工操作和自动放量

| 有人做了 | 结果 |
|----------|------|
| 手动改了灰度规则 | 自动放量暂停，避免下一步把人改的规则覆盖掉；确认后点“继续” |
| 手动全量、撤销，或全量发布时选择“结束灰度” | 门禁观察和自动放量随之结束 |
| 重新灰度发布了新内容 | 旧的观察结束，门禁对新内容重新开始 |
| 关闭了门禁 | 自动放量暂停；只观察的灰度不再观察 |

## 多副本

判定由主节点做（和定时发布一样），状态都在数据库里，主节点切换后新的主节点接着做。每次状态变化（放量一步、全量、撤销、暂停）都在一个写事务里检查版本号和灰度本身，所以即使短时间里有两个副本都以为自己是主节点，同一步也只会做一次。慢的指标来源不会拖住定时发布：两者是分开的循环。

## Webhook、审计和监控指标

Webhook 新增事件（`message` 字段是一句说明，`percent` 是当时的灰度比例）：

| 事件 | 时机 |
|------|------|
| `release.gate-fail` | 门禁判定失败并撤销或暂停 |
| `release.rollout-start` / `-step` / `-done` | 开始自动放量 / 放量一步 / 自动全量 |
| `release.rollout-paused` / `-resumed` / `-stopped` | 暂停（人工、拿不到指标或门禁关闭）/ 继续 / 停止 |

撤销和全量还会照常发 `release.abort`、`release.promote`。

审计日志里，门禁做的操作记在 `metric-gate` 名下：`gate.abort`、`rollout.step`、`gray.promote`、`rollout.pause`；人的操作有 `gate.update`、`rollout.start`、`rollout.pause`、`rollout.resume`、`rollout.stop`。

`/metrics` 新增 `dbollo_gate_evaluations_total{result="pass|fail|unknown"}` 和 `dbollo_gate_aborts_total`。`result="unknown"` 一直在涨，通常说明指标来源出了问题。

## 接口

都在 `/api/apps/{app}/envs/{env}/clusters/{cluster}/namespaces/{ns}` 下，Open API 令牌也能用（改门禁要负责人权限，`openapi:write` 令牌相当于编辑者，改不了门禁）：

| 方法和路径 | 说明 |
|------------|------|
| `GET  .../rollout` | 门禁设置、可用来源、当前（或上一次）观察和最近 30 次判定 |
| `PUT  .../metric-gate` | 保存门禁 |
| `POST .../metric-gate/test` | 用请求体里的设置试算一次，不保存、不动灰度 |
| `POST .../rollout` | 开始自动放量，可带 `steps`、`observe`、`minPasses`，以及窗口外的 `emergency` / `emergencyReason` |
| `POST .../rollout/pause` / `resume` / `stop` | 暂停 / 继续 / 停止 |
| `POST /api/alerts` | Alertmanager webhook，需要 `alerts` 令牌 |

## 限制

- 门禁按“命名空间 + 环境”配置，不能按集群分别配置；查询里可以用 `{{cluster}}` 区分。
- 每个门禁只能用一个指标来源。
- 判定看的是查询结果，不知道你的指标是否真的来自这个配置的实例；变量里的实例 ID 和 IP 来自 SDK 上报，要和指标标签对得上。
- 导出导入（`dbollo export` / `import`）暂不包含门禁设置。
- 2.0 的“按效果灰度”会在这套门禁上加 SDK 上报的质量分、成本等指标来源，见[路线图](ROADMAP.md)。

## 演练

用两个副本（PostgreSQL）、本地 Prometheus 3.5、Alertmanager 0.28 和一个模拟 30 个实例的演示服务跑过下面几种情况（灰度组错误率 < 5%，每 5 秒判定，连续 2 次失败撤销，步骤 10/30/60/100，每步观察 20 秒）：

| 场景 | 结果 |
|------|------|
| 新版本正常 | 10% → 30% → 60% → 全量，约 65 秒，30 个实例都拿到新版本 |
| 新版本让灰度实例 30% 的请求出错 | 第一次失败后第二次判定撤销，从开始约 10 秒，灰度实例回到线上版本 |
| 放量途中停掉 Prometheus | 一直“不确定”，30 秒后暂停；继续停 30 秒灰度不变；Prometheus 恢复后仍保持暂停，人工继续后正常放到全量 |
| 放量途中 `kill -9` 主节点 | 约 11 秒后另一个副本成为主节点，接着放量到全量，只产生一次全量发布 |
| 只用告警判定 | Prometheus 告警经 Alertmanager 推到 `/api/alerts`，约 8 秒后撤销灰度 |

# Dbollo Java SDK

Dbollo 的官方 Java 客户端，以及 Spring Boot 集成。

| 模块 | 说明 |
| --- | --- |
| `dbollo-client` | 纯 Java 客户端，**零第三方依赖**（只用 JDK 自带的 `java.net.http`）。拉取配置、SSE 实时推送（自动退回长轮询）、本地文件缓存兜底、变更回调、灰度标签、访问令牌 |
| `dbollo-spring-boot-starter` | 把 Dbollo 作为最高优先级的 `PropertySource` 注入 Spring `Environment`；`@Value`、`@ConfigurationProperties` 热更新；发布 `DbolloConfigChangedEvent` |

运行要求：Java 17+。Starter 支持 Spring Boot 3.x 与 4.x（CI 在 3.5 和 4.2 上都跑全部测试）。

## 安装

会发布在 Maven Central（发布账号还在配置，暂时还没上架；在那之前请用下面从源码安装的方式）。版本号和 Dbollo 的 [Releases](https://github.com/Chenfyuan/dbollo/releases) 一致，最新版本见 [central.sonatype.com](https://central.sonatype.com/artifact/io.github.chenfyuan.dbollo/dbollo-client)。

```xml
<!-- 纯 Java -->
<dependency>
  <groupId>io.github.chenfyuan.dbollo</groupId>
  <artifactId>dbollo-client</artifactId>
  <version>1.4.0</version>
</dependency>

<!-- Spring Boot -->
<dependency>
  <groupId>io.github.chenfyuan.dbollo</groupId>
  <artifactId>dbollo-spring-boot-starter</artifactId>
  <version>1.4.0</version>
</dependency>
```

Gradle：

```kotlin
implementation("io.github.chenfyuan.dbollo:dbollo-client:1.4.0")
// 或
implementation("io.github.chenfyuan.dbollo:dbollo-spring-boot-starter:1.4.0")
```

内网访问不了 Maven Central 时，可以从源码安装到本地仓库，或发布到公司内部的 Maven 私服：

```bash
cd sdk/java
mvn -B install -DskipTests                     # 安装到 ~/.m2
# 或发布到私服（在 settings.xml 里配置好 id 为 nexus 的账号）
mvn -B deploy -DskipTests -DaltDeploymentRepository=nexus::https://nexus.example.com/repository/maven-releases/
```

## 纯 Java

```java
DbolloClient client = DbolloClient.start(DbolloOptions.builder()
        .server("http://dbollo.internal:8080")
        .app("order-service")
        .env("PRO")
        .namespaces("application", "risk-rules")
        .token(System.getenv("DBOLLO_TOKEN"))      // client 令牌：新应用默认要求；读取敏感配置也需要
        .labels("canary")                          // 参与标签灰度，可选
        .cacheDir(Path.of("/var/cache/dbollo"))    // 本地缓存，服务端不可用时兜底
        .build());

String url = client.getProperty("application", "db.url");
int poolSize = client.getInt("application", "pool.size", 10);
String rules = client.getContent("risk-rules");    // json / yaml / text 命名空间取原文

client.addChangeListener(e -> {
    for (ConfigChange c : e.changes()) {
        log.info("{} {}: {} -> {}", c.type(), c.key(), c.oldValue(), c.newValue());
    }
}, "application");                                 // 不传命名空间则监听全部

// 应用退出时
client.close();
```

行为说明：

- `start` 会同步拉取全部命名空间。某个命名空间拉不到时读本地缓存（`getSnapshot(ns).get().fromCache()` 为 true），缓存也没有才抛 `DbolloException`。
- 推送默认走 SSE；服务端或网关不支持 SSE（404/405/非 `text/event-stream`，或连续 3 次建连无数据）时自动切到长轮询，5 分钟后再尝试 SSE。也可以用 `.transport(Transport.LONG_POLLING)` 固定。
- 断线后按 1s、2s、4s… 重连（上限 `maxBackoff`，默认 30s），重连时带上已知版本，期间漏掉的发布会立即补上。
- 每 5 分钟用 ETag 做一次兜底校验（未变化时服务端返回 304，几乎零开销），可用 `refreshInterval` 调整或设为 0 关闭。
- 回调在单独的线程里按顺序执行，一个回调抛异常不影响其他回调。
- 本地缓存文件与 Go SDK 格式相同（`应用+环境+集群+命名空间.json`，权限 600），两种 SDK 可以共用一个缓存目录。
- 未带令牌时敏感配置不会下发，`getSnapshot(ns).get().redacted()` 会列出被隐藏的键，并打一条警告日志。
- 新建的应用默认要求客户端令牌：没带或带错时服务端返回 401，有本地缓存就先用缓存启动并在日志里写明“server refused the client token”，没有缓存则启动失败；配好令牌后自动恢复。
- 应用处于观察模式（`warn`）时，不带令牌也能拉取，但服务端会在响应头 `X-Dbollo-Auth-Warning` 里提醒，SDK 在日志里打一条警告（每个客户端只打一次）。三种模式和老应用的切换步骤见[客户端鉴权指南](../../docs/CLIENT-AUTH.md)。

## Spring Boot

```yaml
spring:
  application:
    name: order-service        # 默认作为 Dbollo 的 app
dbollo:
  server: http://dbollo.internal:8080
  env: PRO
  namespaces: application, risk-rules, feature-flags   # 前面的优先级更高
  token: ${DBOLLO_TOKEN:}
  labels: canary
```

```java
@Component
class PaymentService {
    @Value("${payment.timeout:3s}")
    Duration timeout;                       // 发布后自动更新

    @Value("${risk.limits.qps:100}")        // YAML 命名空间会展开成 risk.limits.qps 这样的键
    int qps;
}

@ConfigurationProperties("payment")
class PaymentProperties { /* getter / setter，发布后自动重新绑定 */ }

@Component
class ConfigWatcher {
    @EventListener
    void on(DbolloConfigChangedEvent e) {
        log.info("命名空间 {} 变化：{}", e.getNamespace(), e.getChangedPropertyKeys());
    }
}

// 也可以直接注入客户端
@Autowired DbolloClient dbolloClient;
```

工作方式：

- 在 `application.properties` / `application.yml` 读取完之后、应用上下文创建之前加载 Dbollo，所以 `@ConditionalOnProperty`、数据源配置等都能读到 Dbollo 的值。
- Dbollo 的值优先级最高，会覆盖本地配置文件、环境变量和命令行参数中的同名键；本地独有的键照常可用。
- properties 命名空间原样使用；YAML 与 JSON 命名空间按 Spring 的规则展开（`a.b.c`、`list[0]`）；text 命名空间不进入 `Environment`，用 `DbolloClient#getContent` 读取。
- 发布到达后依次：更新 `Environment` → 重新注入用到变化键的 `@Value` 字段和 setter（包括 SpEL）→ 重新绑定前缀覆盖变化键的 `@ConfigurationProperties` → 发布 `DbolloConfigChangedEvent`。
- 没有配置 `dbollo.server` 时什么都不做，方便本地开发。

配置项（均以 `dbollo.` 开头）：

| 配置 | 默认值 | 说明 |
| --- | --- | --- |
| `enabled` | `true` | 总开关 |
| `server` | — | 服务端地址，不配置则不启用 |
| `app` | `spring.application.name` | 应用 ID |
| `env` | — | 环境，如 DEV / FAT / UAT / PRO |
| `cluster` | `default` | 集群 |
| `namespaces` | `application` | 命名空间，前面的优先 |
| `token` | — | 客户端访问令牌（`dbk_…`） |
| `labels` | — | 灰度标签 |
| `instance-id` / `ip` | 主机名-进程号 / 服务端看到的地址 | 上报给服务端的实例信息 |
| `cache-enabled` / `cache-dir` | `true` / `~/.dbollo/cache` | 本地缓存 |
| `transport` | `auto` | `auto`、`sse`、`long-polling` |
| `refresh-interval` | `5m` | 兜底校验间隔，`0` 关闭 |
| `max-backoff` | `30s` | 重连最大间隔 |
| `connect-timeout` / `request-timeout` | `5s` / `10s` | 超时 |
| `fail-fast` | `true` | 服务端和本地缓存都拿不到配置时阻止启动；设为 `false` 则跳过 Dbollo 继续启动 |
| `auto-update-injected-values` | `true` | 热更新 `@Value` |
| `auto-rebind-configuration-properties` | `true` | 热更新 `@ConfigurationProperties` |

已知限制：

- 构造器参数上的 `@Value`、通过构造器绑定的 `@ConfigurationProperties`（record 等）只在启动时注入，不会热更新（构造器绑定的 `@ConfigurationProperties` 在变化时会打一条警告）。需要热更新的请用字段 / setter。
- 从 Dbollo 删除某个键后，`@ConfigurationProperties` 对象里对应的字段保留原值（Spring Binder 只会写入存在的键）；`Environment` 和 `@Value` 会正确回落到本地配置或默认值。
- 不提供 `@RefreshScope`，热更新不会重建 Bean。数据源连接池这类需要重建的对象，可以监听 `DbolloConfigChangedEvent` 自行处理。

## 测试

```bash
make build   # 在仓库根目录构建服务端
cd sdk/java
mvn -B verify -Ddbollo.server.binary=$PWD/../../bin/dbollo                 # Spring Boot 3.5
mvn -B verify -Ddbollo.server.binary=$PWD/../../bin/dbollo -Dspring-boot.version=4.2.1
```

集成测试会在临时目录启动一个真实的 Dbollo 服务端。没有提供服务端二进制时集成测试会被跳过，单元测试照常运行。

| 测试 | 内容 |
| --- | --- |
| 客户端单元测试（16） | 请求参数与令牌、SSE 变更与差异计算、监听隔离与过滤、SSE 不可用时退回长轮询、断线补推、ETag/304、从本地缓存启动、读取 Go SDK 写的缓存、错误信息、properties 渲染、JSON 解析 |
| 客户端集成测试（5） | 标签灰度只推给匹配实例并全量、令牌解锁敏感配置、YAML/JSON 原文、长轮询、新应用默认要求令牌（SSE 与长轮询都带令牌）、观察模式只提醒一次、服务端宕机后从缓存启动并在恢复后自动重连收到新发布 |
| Starter 单元测试（3） | YAML/JSON 展开、占位符解析 |
| Starter 集成测试（3） | 带 client 令牌接入默认强制鉴权的应用、注入优先级、`@Value` 字段 / setter / SpEL 热更新、`@ConfigurationProperties` 重新绑定（含新增键）、YAML 删除键、变更事件、从本地缓存启动、`fail-fast`、未配置时不启用 |

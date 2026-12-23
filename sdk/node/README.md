# Dbollo Node.js SDK

Dbollo 的官方 Node.js 客户端，用 TypeScript 编写，自带类型声明。**零运行时依赖**（使用 Node 内置的 `fetch`），读取 YAML 命名空间时可选装 `yaml`。

- 拉取配置、SSE 实时推送（自动退回长轮询）、本地文件缓存兜底、变更回调与异步迭代器、灰度标签、访问令牌
- 同时提供 ESM 和 CommonJS
- JSON / YAML 命名空间可按 Spring 规则展开成扁平键

运行要求：Node.js 20+（CI 在 20 和 22 上跑全部测试）。

## 安装

会发布在 [npm](https://www.npmjs.com/package/dbollo)（发布账号还在配置，暂时还没上架；在那之前请用下面从源码安装的方式）。版本号和 Dbollo 的 [Releases](https://github.com/Chenfyuan/dbollo/releases) 一致，每个版本都带 npm 的来源证明（provenance），能核对它是从这个仓库的 GitHub Actions 构建的：

```bash
npm install dbollo
npm install yaml                       # 用到 YAML 命名空间时
```

内网访问不了 npm 时，可以从源码打包后安装，或上传到公司内部的 npm 私服：

```bash
cd sdk/node
npm ci && npm pack                     # 生成 dbollo-<版本号>.tgz（会先自动构建）

cd /path/to/your-app
npm install /path/to/dbollo-<版本号>.tgz
npm install yaml                       # 用到 YAML 命名空间时
```

也可以在应用里直接 `npm install /path/to/dbollo/sdk/node`（npm 会执行 `prepare` 构建）。

## 使用

```ts
import { DbolloClient } from 'dbollo';           // CommonJS: const { DbolloClient } = require('dbollo')

const client = await DbolloClient.start({
  server: 'http://dbollo.internal:8080',
  app: 'order-service',
  env: 'PRO',
  namespaces: ['application', 'risk-rules'],     // 前面的优先级更高
  token: process.env.DBOLLO_TOKEN,               // client 令牌：新应用默认要求；读取敏感配置也需要
  labels: ['canary'],                            // 参与标签灰度，可选
  cacheDir: '/var/cache/dbollo',                 // 本地缓存，服务端不可用时兜底
});

const url = client.get('application', 'db.url');
const poolSize = client.getInt('application', 'pool.size', 10);
const timeout = client.getProperty('timeout', '3s');   // 按顺序在所有 properties 命名空间里找
const rules = client.getContent('risk-rules');          // json / yaml / text 命名空间取原文
const limits = client.flatten('risk-rules');            // { 'limits.qps': '100', ... }
const flags = client.getDocument<{ newCheckout: boolean }>('flags');

const off = client.onChange(async (e) => {               // 不传命名空间则监听全部
  for (const c of e.changes) console.log(c.type, c.key, c.oldValue, '->', c.newValue);
}, 'application');

for await (const e of client.changes('risk-rules')) {    // 或者用异步迭代器，close() 后结束
  reloadRules(client.getDocument('risk-rules'));
}

// 应用退出时
await client.close();
```

## 行为说明

- `start` 会拉取全部命名空间。某个命名空间拉不到时读本地缓存（`getSnapshot(ns)?.fromCache` 为 true），缓存也没有才抛 `DbolloError`。
- 推送默认走 SSE；服务端或网关不支持 SSE（404/405/非 `text/event-stream`，或连续 3 次建连无数据）时自动切到长轮询，5 分钟后再尝试 SSE。也可以用 `transport: 'long-polling'` 固定。
- 断线后按 1s、2s、4s… 重连（上限 `maxBackoffMs`，默认 30s），重连时带上已知版本，期间漏掉的发布会立即补上。事件流 70 秒没有任何数据（服务端每 20 秒发心跳）会主动重连。
- 每 5 分钟用 ETag 做一次兜底校验（未变化时服务端返回 304），可用 `refreshIntervalMs` 调整或设为 0 关闭。后台定时器不会阻止进程退出。
- 回调按顺序执行（返回 Promise 的会等它完成再执行下一个），一个回调抛错不影响其他回调。
- 本地缓存文件与 Go、Java、Python SDK 格式相同（`应用+环境+集群+命名空间.json`，权限 600），可以共用一个缓存目录。
- 未带令牌时敏感配置不会下发，`getSnapshot(ns)?.redacted` 会列出被隐藏的键，并打一条警告日志。
- 新建的应用默认要求客户端令牌：没带或带错时服务端返回 401，有本地缓存就先用缓存启动并在日志里写明“server refused the client token”，没有缓存则启动失败；配好令牌后自动恢复。
- 应用处于观察模式（`warn`）时，不带令牌也能拉取，但服务端会在响应头 `X-Dbollo-Auth-Warning` 里提醒，SDK 在日志里打一条警告（每个客户端只打一次）。三种模式和老应用的切换步骤见[客户端鉴权指南](../../docs/CLIENT-AUTH.md)。
- 需要走代理或自定义 TLS 时，传入 `fetch` 选项（例如绑定了 undici `ProxyAgent` 的 fetch）。

## 配置项

| 选项 | 默认值 | 说明 |
| --- | --- | --- |
| `server` / `app` / `env` | — | 必填 |
| `cluster` | `default` | 集群 |
| `namespaces` | `['application']` | 命名空间，前面的优先 |
| `token` | — | 客户端访问令牌（`dbk_…`） |
| `labels` | — | 灰度标签 |
| `instanceId` / `ip` | 主机名-进程号 / 服务端看到的地址 | 上报给服务端的实例信息 |
| `cacheDir` | 不启用 | 本地缓存目录 |
| `transport` | `auto` | `auto`、`sse`、`long-polling` |
| `requestTimeoutMs` | 10000 | 请求超时 |
| `longPollTimeoutMs` | 60000 | 长轮询挂起时长 |
| `sseIdleTimeoutMs` | 70000 | 事件流静默多久后重连 |
| `refreshIntervalMs` | 300000 | 兜底校验间隔，`0` 关闭 |
| `maxBackoffMs` | 30000 | 重连最大间隔 |
| `sseRetryAfterMs` | 300000 | `auto` 模式退回长轮询后多久再试 SSE |
| `fetch` | 全局 `fetch` | 自定义请求实现 |
| `parseYaml` | 已安装时用 `yaml` 包 | 自定义 YAML 解析 |
| `logger` | 警告和错误打到控制台 | 任何带 `debug/info/warn/error` 的对象，如 pino |

## 示例

先 `npm run build`，再运行：

- [examples/basic.mjs](examples/basic.mjs)：打印全部配置并用 `for await` 实时输出变更
- [examples/basic.cjs](examples/basic.cjs)：CommonJS 与回调写法

## 测试

```bash
make build                                   # 在仓库根目录构建服务端
cd sdk/node
npm ci
DBOLLO_SERVER_BINARY=$PWD/../../bin/dbollo npm test
```

集成测试会在临时目录启动一个真实的 Dbollo 服务端。没有提供服务端二进制时集成测试会被跳过（设置 `DBOLLO_IT_REQUIRED=1` 则改为失败），单元测试照常运行。

| 测试 | 内容 |
| --- | --- |
| 客户端单元测试（18） | 请求参数与令牌、SSE 变更与差异计算、监听隔离与过滤、取消订阅与异步迭代器、SSE 不可用时退回长轮询、断线补推、静默重连、ETag/304、从本地缓存启动、读取 Go SDK 写的缓存、错误信息、properties 渲染、快速关闭、自定义 fetch、参数校验 |
| 展开与解析（5） | JSON / YAML 展开、多文档 YAML、自定义 YAML 解析、text 命名空间 |
| 集成测试（7） | 标签灰度只推给匹配实例并全量、令牌解锁敏感配置、YAML/JSON 原文与展开、推送延迟、长轮询、异步迭代器、新应用默认要求令牌（SSE 与长轮询都带令牌）、观察模式只提醒一次、服务端宕机后从缓存启动并在恢复后自动重连收到新发布 |

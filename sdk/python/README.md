# Dbollo Python SDK

Dbollo 的官方 Python 客户端。**零第三方依赖**（只用标准库），读取 YAML 命名空间时可选装 PyYAML。

- 拉取配置、SSE 实时推送（自动退回长轮询）、本地文件缓存兜底、变更回调、灰度标签、访问令牌
- 同步客户端 `DbolloClient`（后台线程）与 asyncio 客户端 `AsyncDbolloClient`
- 完整类型标注（带 `py.typed`），JSON / YAML 命名空间可按 Spring 规则展开成扁平键

运行要求：Python 3.10+（CI 在 3.10 和 3.13 上跑全部测试）。

## 安装

会发布在 [PyPI](https://pypi.org/project/dbollo/)（发布账号还在配置，暂时还没上架；在那之前请用下面从源码安装的方式）。版本号和 Dbollo 的 [Releases](https://github.com/Chenfyuan/dbollo/releases) 一致：

```bash
pip install dbollo
pip install "dbollo[yaml]"             # 同时装 PyYAML，用于 YAML 命名空间
```

内网访问不了 PyPI 时，可以从源码安装，或上传到公司内部的 PyPI 私服：

```bash
pip install ./sdk/python               # 在仓库根目录
pip install "./sdk/python[yaml]"       # 同时装 PyYAML，用于 YAML 命名空间

# 或打成 wheel 再分发 / 上传私服
pip wheel ./sdk/python -w dist/ --no-deps
```

在其他项目的 `requirements.txt` 里也可以直接引用仓库路径：`dbollo[yaml] @ file:///path/to/dbollo/sdk/python`。

## 同步客户端

```python
from dbollo import DbolloClient

client = DbolloClient.start(
    server="http://dbollo.internal:8080",
    app="order-service",
    env="PRO",
    namespaces=["application", "risk-rules"],   # 前面的优先级更高
    token=os.environ.get("DBOLLO_TOKEN"),       # client 令牌：新应用默认要求；读取敏感配置也需要
    labels=["canary"],                          # 参与标签灰度，可选
    cache_dir="/var/cache/dbollo",              # 本地缓存，服务端不可用时兜底
)

url = client.get("application", "db.url")
pool_size = client.get_int("application", "pool.size", 10)
timeout = client.get_property("timeout", "3s")  # 按顺序在所有 properties 命名空间里找
rules = client.get_content("risk-rules")        # json / yaml / text 命名空间取原文
limits = client.flatten("risk-rules")           # {"limits.qps": "100", ...}

@client.on_change("application")                # 不传命名空间则监听全部
def on_change(e):
    for c in e.changes:
        log.info("%s %s: %r -> %r", c.type.value, c.key, c.old_value, c.new_value)

# 应用退出时（也可以用 with DbolloClient.start(...) as client:）
client.close()
```

## asyncio

```python
from dbollo import AsyncDbolloClient

async with await AsyncDbolloClient.start(server=..., app="order-service", env="PRO") as client:
    qps = client.get_int("application", "rate.limit", 100)   # 读取不走网络，可以直接调用

    @client.on_change("application")
    async def reload(e):                                     # 回调可以是协程，在事件循环里按顺序执行
        if e.is_changed("pool.size"):
            await pool.resize(int(e.get_change("pool.size").new_value))

    async for e in client.changes():                         # 或者用异步迭代器
        print(e.namespace, e.changed_keys)
```

`AsyncDbolloClient` 复用同步客户端的后台线程，`start`、`refresh`、`close` 通过 `asyncio.to_thread` 执行，不会阻塞事件循环。

## 行为说明

- `start` 会同步拉取全部命名空间。某个命名空间拉不到时读本地缓存（`get_snapshot(ns).from_cache` 为 True），缓存也没有才抛 `DbolloError`。
- 推送默认走 SSE；服务端或网关不支持 SSE（404/405/非 `text/event-stream`，或连续 3 次建连无数据）时自动切到长轮询，5 分钟后再尝试 SSE。也可以用 `transport="long-polling"` 固定。
- 断线后按 1s、2s、4s… 重连（上限 `max_backoff`，默认 30s），重连时带上已知版本，期间漏掉的发布会立即补上。事件流 70 秒没有任何数据（服务端每 20 秒发心跳）会主动重连。
- 每 5 分钟用 ETag 做一次兜底校验（未变化时服务端返回 304），可用 `refresh_interval` 调整或设为 0 关闭。
- 回调在单独的线程里按顺序执行，一个回调抛异常不影响其他回调；也可以传 `listener_executor=` 交给自己的线程池。
- 本地缓存文件与 Go、Java、Node.js SDK 格式相同（`应用+环境+集群+命名空间.json`，权限 600），可以共用一个缓存目录。
- 未带令牌时敏感配置不会下发，`get_snapshot(ns).redacted` 会列出被隐藏的键，并打一条警告日志。
- 新建的应用默认要求客户端令牌：没带或带错时服务端返回 401，有本地缓存就先用缓存启动并在日志里写明“server refused the client token”，没有缓存则启动失败；配好令牌后自动恢复。
- 应用处于观察模式（`warn`）时，不带令牌也能拉取，但服务端会在响应头 `X-Dbollo-Auth-Warning` 里提醒，SDK 在日志里打一条警告（每个客户端只打一次）。三种模式和老应用的切换步骤见[客户端鉴权指南](../../docs/CLIENT-AUTH.md)。
- 日志走标准库 `logging`，logger 名为 `dbollo`。

## 配置项

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `server` / `app` / `env` | — | 必填 |
| `cluster` | `default` | 集群 |
| `namespaces` | `["application"]` | 命名空间，前面的优先；也接受逗号分隔的字符串 |
| `token` | — | 客户端访问令牌（`dbk_…`） |
| `labels` | — | 灰度标签 |
| `instance_id` / `ip` | 主机名-进程号 / 服务端看到的地址 | 上报给服务端的实例信息 |
| `cache_dir` | 不启用 | 本地缓存目录 |
| `transport` | `auto` | `auto`、`sse`、`long-polling` |
| `connect_timeout` / `request_timeout` | 5 / 10 秒 | 超时 |
| `long_poll_timeout` | 60 秒 | 长轮询挂起时长 |
| `sse_idle_timeout` | 70 秒 | 事件流静默多久后重连 |
| `refresh_interval` | 300 秒 | 兜底校验间隔，`0` 关闭 |
| `max_backoff` | 30 秒 | 重连最大间隔 |
| `sse_retry_after` | 300 秒 | `auto` 模式退回长轮询后多久再试 SSE |
| `ssl_context` | 系统默认 | 自定义 HTTPS 证书校验 |

也可以先构造 `DbolloOptions(...)` 再传给 `DbolloClient.start(options)`。

## 示例

- [examples/basic.py](examples/basic.py)：打印全部配置并实时输出变更
- [examples/asyncio_watch.py](examples/asyncio_watch.py)：协程回调与 `async for`

## 测试

```bash
make build                                   # 在仓库根目录构建服务端
cd sdk/python
pip install -e ".[test]"
DBOLLO_SERVER_BINARY=$PWD/../../bin/dbollo pytest
```

集成测试会在临时目录启动一个真实的 Dbollo 服务端。没有提供服务端二进制时集成测试会被跳过（设置 `DBOLLO_IT_REQUIRED=1` 则改为失败），单元测试照常运行。

| 测试 | 内容 |
| --- | --- |
| 客户端单元测试（16） | 请求参数与令牌、SSE 变更与差异计算、监听隔离与过滤、装饰器与移除、SSE 不可用时退回长轮询、断线补推、ETag/304、自定义线程池、从本地缓存启动、读取 Go SDK 写的缓存、错误信息、properties 渲染、快速关闭、参数校验 |
| 展开与解析（4） | JSON / YAML 展开、多文档 YAML、text 命名空间 |
| asyncio（1） | 协程回调与异步迭代器 |
| 集成测试（7） | 标签灰度只推给匹配实例并全量、令牌解锁敏感配置、YAML/JSON 原文与展开、推送延迟、长轮询、asyncio、新应用默认要求令牌（SSE 与长轮询都带令牌）、观察模式只提醒一次、服务端宕机后从缓存启动并在恢复后自动重连收到新发布 |

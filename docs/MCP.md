# Dbollo MCP 服务器（只读）

[English](MCP.en.md) · **简体中文**

`dbollo mcp` 是一个 [Model Context Protocol](https://modelcontextprotocol.io)（MCP）服务器，让 Claude Desktop、Claude Code、Cursor、VS Code 等 AI 助手直接查询 Dbollo：应用、环境、集群、命名空间、当前配置、发布记录、版本差异、环境对比和变更历史。

它**只读**：没有任何修改、发布、回滚、灰度或审批的工具。要改配置，仍然在控制台或用 Open API 操作。

可以这样问 AI 助手：

- “order-service 在 PRO 现在的超时是多少？上一次是谁改的？”
- “对比一下 order-service 的 UAT 和 PRO，哪些 key 不一样？”
- “哪些应用配置了 `mysql-dev.internal`？”
- “payment-gateway 昨天发布了什么？跟上一个版本比改了哪些？”
- “现在有哪些待审批的发布申请？”

## 目录

- [安全设计](#安全设计)
- [准备凭证](#准备凭证)
- [运行方式](#运行方式)
- [客户端配置](#客户端配置)
- [让 Agent 改草稿（--drafts）](#让-agent-改草稿--drafts)
- [工具一览](#工具一览)
- [打码规则](#打码规则)
- [参数](#参数)
- [已知限制](#已知限制)
- [测试](#测试)

## 安全设计

- **默认只读**：15 个工具全部标记为只读（`readOnlyHint`）。改草稿的工具要显式加 `--drafts` 才有，见[让 Agent 改草稿](#让-agent-改草稿--drafts)。MCP 服务器内部的 HTTP 客户端只放行 GET，其他方法在发出前就被拒绝；唯一的例外是用户名密码模式下登录用的 `POST /api/login`。
- **权限跟着调用者走**：MCP 服务器通过 Dbollo 的管理接口（`/api`）读取，每次都带着调用者自己的令牌或登录会话，所以服务端的权限检查原样生效：应用令牌只能看自己的应用，限定了环境的令牌看不到别的环境的配置，搜索、变更历史和审批申请里也只有自己环境的条目，普通用户只能看自己加入的应用。
- **HTTP 模式不保存任何凭证**：每个请求都必须带 `Authorization: Bearer <Dbollo Open API 令牌>`，MCP 服务器先向 Dbollo 确认令牌有效，再用它处理这一个请求。不同的人用各自的令牌，各看各的。
- **敏感配置不出明文**：标记为“敏感”的配置项在离开 Dbollo 之前就被服务端替换成 `••••••`；MCP 服务器从不调用“查看明文”（reveal）接口，也不调用会返回解密值的客户端拉取接口（`/v1`）。在此之上，它还会按键名再打一层码（见[打码规则](#打码规则)），覆盖没有标记为敏感、但看起来像密码或令牌的值。
- **单独的子命令**：MCP 服务器是 `dbollo` 二进制里的 `mcp` 子命令，和 `import-apollo` 一样作为 Dbollo 的客户端运行，不在 Dbollo 服务进程里，也不碰数据库。服务端不需要任何改动或开关，出了问题直接停掉这个进程即可。

为什么做成子命令而不是服务端内置的 `/mcp` 接口：所有权限判断和打码都留在服务端一处；MCP 服务器可以跑在开发者自己的电脑上（stdio），也可以单独部署（HTTP），升级、限流、下线都不影响配置中心本身；同一个二进制，不用另外安装。

## 准备凭证

二选一：

1. **应用的 Open API 只读令牌（推荐）**：在控制台“应用设置 → 访问令牌”创建权限为“Open API 只读”的令牌，可以限定环境。一个令牌只能看一个应用。
2. **Dbollo 用户**：用户名加密码，看到的和这个用户在控制台看到的一样（管理员能看全部应用）。建议给 AI 助手单独建一个只读用户，只加入需要的应用并设为“只读者”。只在 stdio 模式可用。

> MCP 服务器只调用 GET 接口，所以即使给了“Open API 读写与发布”令牌或编辑者账号也不会写入任何东西。但按最小权限原则，仍然建议用只读令牌或只读者。

## 运行方式

### stdio（默认）

由 AI 客户端启动和管理，凭证放在环境变量里：

```bash
# 用应用令牌
DBOLLO_SERVER=http://dbollo.internal:8080 DBOLLO_TOKEN=dbk_xxx dbollo mcp

# 用 Dbollo 用户
DBOLLO_SERVER=http://dbollo.internal:8080 DBOLLO_USER=ai-reader DBOLLO_PASSWORD=... dbollo mcp
```

启动时会先用凭证读一次 `/api/me`，凭证不对会直接退出并在标准错误里说明原因（客户端的 MCP 日志里能看到）。用户名密码模式下会话过期会自动重新登录。

没有装 `dbollo` 的话，可以用 Docker 镜像：

```bash
docker run --rm -i -e DBOLLO_SERVER=http://dbollo.internal:8080 -e DBOLLO_TOKEN=dbk_xxx ghcr.io/chenfyuan/dbollo mcp
```

### Streamable HTTP

给团队共用，或者给不能启动本地进程的客户端用：

```bash
dbollo mcp --server http://dbollo.internal:8080 --http 0.0.0.0:8090
# 地址：http://<主机>:8090/mcp，健康检查：/healthz
```

- 每个请求都要带 `Authorization: Bearer <Dbollo Open API 令牌>`；没带或令牌无效返回 401。确认过的令牌缓存 30 秒。
- 无状态（不使用 `Mcp-Session-Id`），可以多副本放在负载均衡后面。
- 令牌是明文传输的，**跨机器访问时请放在 HTTPS 后面**。用同一台机器上的 Nginx 反向代理时保持 Nginx 默认的 Host 头（不要 `proxy_set_header Host $host`），否则会被防 DNS 重绑定的检查拒绝（403）；并关掉缓冲：

```nginx
location /mcp {
    proxy_pass http://127.0.0.1:8090;
    proxy_http_version 1.1;
    proxy_buffering off;
}
```

- HTTP 模式只接受 Open API 令牌，不支持用户名密码，也不支持 OAuth 登录。

## 客户端配置

下面的 `dbollo` 都可以换成二进制的完整路径（Windows 上如 `C:\dbollo\dbollo.exe`）。

### Claude Code

```bash
# stdio
claude mcp add dbollo -e DBOLLO_SERVER=http://dbollo.internal:8080 -e DBOLLO_TOKEN=dbk_xxx -- dbollo mcp

# HTTP
claude mcp add --transport http dbollo https://mcp.dbollo.internal/mcp --header "Authorization: Bearer dbk_xxx"

claude mcp list   # 应显示 ✓ Connected
```

默认只对当前项目生效，加 `--scope user` 对所有项目生效。

### Claude Desktop

编辑 `claude_desktop_config.json`（macOS：`~/Library/Application Support/Claude/`，Windows：`%APPDATA%\Claude\`），然后重启 Claude Desktop：

```json
{
  "mcpServers": {
    "dbollo": {
      "command": "dbollo",
      "args": ["mcp"],
      "env": {
        "DBOLLO_SERVER": "http://dbollo.internal:8080",
        "DBOLLO_TOKEN": "dbk_xxx"
      }
    }
  }
}
```

### Cursor

`~/.cursor/mcp.json` 或项目里的 `.cursor/mcp.json`：

```json
{
  "mcpServers": {
    "dbollo": {
      "command": "dbollo",
      "args": ["mcp"],
      "env": { "DBOLLO_SERVER": "http://dbollo.internal:8080", "DBOLLO_TOKEN": "dbk_xxx" }
    }
  }
}
```

用 HTTP 时改成：

```json
{
  "mcpServers": {
    "dbollo": {
      "url": "https://mcp.dbollo.internal/mcp",
      "headers": { "Authorization": "Bearer dbk_xxx" }
    }
  }
}
```

### VS Code（GitHub Copilot）

项目里的 `.vscode/mcp.json`，用输入框收令牌，免得写进文件：

```json
{
  "inputs": [
    { "id": "dbollo-token", "type": "promptString", "description": "Dbollo Open API 令牌", "password": true }
  ],
  "servers": {
    "dbollo": {
      "type": "stdio",
      "command": "dbollo",
      "args": ["mcp"],
      "env": { "DBOLLO_SERVER": "http://dbollo.internal:8080", "DBOLLO_TOKEN": "${input:dbollo-token}" }
    }
  }
}
```

### 其他客户端

支持 stdio 的客户端都按“命令 `dbollo`、参数 `mcp`、环境变量 `DBOLLO_SERVER` 和 `DBOLLO_TOKEN`”配置；支持 Streamable HTTP 的客户端填地址 `/mcp` 和 `Authorization` 请求头。

## 让 Agent 改草稿（--drafts）

默认情况下 MCP 服务器只读。加上 `--drafts`（或 `DBOLLO_MCP_DRAFTS=1`）会多出四个工具，让 AI 助手改草稿、提交发布申请，**最后由人审批**：

| 工具 | 作用 |
|------|------|
| `set_draft_item` | 在草稿里设置一个 key（文档格式是整篇内容），可以设为敏感配置 |
| `delete_draft_item` | 从草稿里删除一个 key |
| `discard_draft` | 放弃整个草稿，恢复成线上版本 |
| `submit_change_request` | 把草稿提交成发布申请，带标题和说明 |

配合使用的是新的令牌权限 **`mcp:draft`**（在「应用设置 → 访问令牌」里选「AI Agent：改草稿、提交发布申请」，只有应用负责人能创建）。Dbollo 服务端对这种令牌做了这些限制，和 MCP 服务器怎么配置无关：

- **只能读、改草稿、提交申请**。服务端按白名单放行请求：读接口、改草稿项、整篇文本、放弃草稿、提交发布、Schema 检查。其他写操作（回滚、灰度、版本标签、到期时间、指标门禁、导出导入、同步、令牌、成员和各种设置）一律 403，错误码 `agent_not_allowed`。
- **一定要有人审批**。即使命名空间没开「发布需要审批」，Agent 提交发布也只会开出发布申请，不会直接发布；不能紧急发布，也不能审批任何申请，包括别人的。
- **看不到敏感值的明文**。不能调用查看明文接口；不能取消敏感标记而保留原值（那样会读到明文），要取消就得同时给新的值。可以写入用户告诉它的新值。
- **审计里标明是 Agent**。所有操作的操作人记为 `agent:令牌名`，控制台的审批列表和审计日志里显示「Agent」标签。
- 令牌照常可以限定应用和环境；建议只授权 DEV、FAT 这类测试环境。

```bash
DBOLLO_SERVER=http://dbollo:8080 DBOLLO_TOKEN=dbk_...（mcp:draft 令牌） dbollo mcp --drafts
```

MCP 服务器这一侧也有一道限制：只有加了 `--drafts`，内部客户端才放行这几个写接口，其他写请求在发出前就被拒绝。用普通 `openapi:write` 令牌配 `--drafts` 时，启动日志会警告：这时写操作按那个令牌自己的权限处理，可能直接发布。

## 工具一览

| 工具 | 用途 | 主要参数 |
| --- | --- | --- |
| `whoami` | 当前以谁的身份读取，是否管理员 | — |
| `list_envs` | 环境列表，哪些是受保护环境 | — |
| `list_apps` | 能看到的应用 | — |
| `get_app` | 应用详情、你的角色、命名空间、每个环境的集群 | `app` |
| `get_config` | 某个命名空间当前生效的发布（键值和渲染后的文本），以及未发布的改动、进行中的灰度、待审批申请、定时发布 | `app` `env` `cluster` `namespace` `draft` |
| `list_releases` | 发布记录，最新在前；`head` 标出客户端正在用的版本 | `app` `env` `cluster` `namespace` `limit` |
| `get_release` | 某次发布的完整内容 | 同上 + `release_id` |
| `diff_releases` | 两次发布之间新增、修改、删除了哪些 key（`from=0` 表示空，`to=draft` 表示草稿） | 同上 + `from` `to` |
| `compare_envs` | 同一命名空间在两个环境或集群之间逐个 key 对比 | `app` `namespace` `left_env` `right_env` `source` |
| `search_configs` | 按 key 或值搜索所有可见应用的配置（敏感值不参与搜索） | `query` |
| `list_change_history` | 变更历史（审计日志）：谁在什么时候改了什么 | `app` `limit` `before` |
| `list_change_requests` | 发布审批申请 | `status` |
| `get_change_request` | 某个审批申请及其改动 | `id` |
| `explain_value` | 某个 key 的值从哪里来：本命名空间、公共命名空间、本应用的覆盖，还是两者合并（文档格式）；是否回退到 default 集群；哪些情况会让部分实例拿到别的值（灰度、版本标签、未发布的草稿）；最近几次改它的发布、发布人和审批人 | `app`、`env`、`cluster`、`namespace`、`key`（json / yaml / text / model-route 不用填） |
| `get_key_history` | 改过某个 key 的发布，从新到旧：新增 / 修改 / 删除、旧值和新值、发布人、时间、审批人 | `app`、`env`、`cluster`、`namespace`、`key`、`limit` |

`cluster` 默认 `default`，`namespace` 默认 `application`。结果以 JSON 文本返回。

## 打码规则

两层：

1. **服务端**：标记为敏感的配置项，值一律是 `••••••`，在配置、发布内容、差异、对比、搜索、审批申请里都一样。这一层不能关闭。
2. **MCP 服务器按键名再打一层**（尽力而为）：
   - 键名匹配 `password`、`passwd`、`pwd`、`passphrase`、`secret`、`token`、`credential`、`private_key`、`access_key`、`api_key`、`signing_key`、`encryption_key` 等（不区分大小写，出现在键名任意位置）的值；
   - YAML、JSON、XML、properties 文本里同样键名的值；
   - `jdbc:...?password=xxx` 这类查询串里的值；
   - URL 里的密码，如 `mysql://app:xxx@db:3306`（这一项即使关掉按键名打码也保留）。

   为了不误伤，布尔值、6 位以内的纯数字（如 `max_tokens=4096`、`token.ttl=30`）和 `${ENV_VAR}` 形式的占位符不打码。

用 `--redact-keys` 换成自己的规则（RE2 正则片段，例如 `--redact-keys 'password|secret|license'`），`--redact-keys off` 关闭第二层。真正的密钥请在 Dbollo 里标记为敏感，按键名打码只是兜底。

## 参数

| 参数 | 环境变量 | 说明 |
| --- | --- | --- |
| `--server` | `DBOLLO_SERVER` | Dbollo 地址，默认 `http://127.0.0.1:8080` |
| — | `DBOLLO_TOKEN` | Open API 令牌（stdio） |
| `--token-file` | `DBOLLO_TOKEN_FILE` | 从文件读令牌 |
| `--user` | `DBOLLO_USER` | Dbollo 用户名（stdio） |
| `--password-file` | `DBOLLO_PASSWORD_FILE` | 从文件读密码；也可以用 `DBOLLO_PASSWORD` |
| `--http` | `DBOLLO_MCP_HTTP` | 以 Streamable HTTP 监听，例如 `127.0.0.1:8090`；不填为 stdio |
| `--redact-keys` | `DBOLLO_MCP_REDACT_KEYS` | 按键名打码的正则，`off` 关闭 |
| `--timeout` | — | 每次请求 Dbollo 的超时，默认 `30s` |

令牌和密码不提供命令行参数，免得出现在进程列表里。

## 已知限制

- 按键名打码是基于规则的兜底，无法识别所有写法；不要依赖它保护真正的密钥。
- HTTP 模式只支持 Bearer 令牌，不支持 OAuth；有些客户端在收到 401 时会尝试 OAuth 登录，配置好 `Authorization` 头即可。
- 结果是 JSON 文本，不带 `structuredContent`，以兼容更多客户端。

## 测试

```bash
cd server && go test ./internal/mcpserver/
```

测试会启动一个真实的 Dbollo（SQLite，设置 `DBOLLO_TEST_DB` 时用 MySQL / PostgreSQL），通过 stdio 等价的内存连接和 Streamable HTTP 两种方式调用所有工具，检查：只注册了只读工具；应用令牌看不到别的应用、限定环境的令牌看不到别的环境；用户只看到自己的应用；敏感值和按键名打码的值在任何输出里都不出现；整个测试过程中 Dbollo 没有收到任何非 GET 请求（登录除外）。

用 [MCP Inspector](https://github.com/modelcontextprotocol/inspector) 手动试：

```bash
# 图形界面
npx @modelcontextprotocol/inspector -e DBOLLO_SERVER=http://127.0.0.1:8080 -e DBOLLO_TOKEN=dbk_xxx dbollo mcp

# 命令行
npx @modelcontextprotocol/inspector --cli -e DBOLLO_SERVER=http://127.0.0.1:8080 -e DBOLLO_TOKEN=dbk_xxx \
    dbollo mcp --method tools/call --tool-name get_config --tool-arg app=order-service --tool-arg env=DEV

# HTTP
npx @modelcontextprotocol/inspector --cli http://127.0.0.1:8090/mcp --transport http \
    --header "Authorization: Bearer dbk_xxx" --method tools/list
```

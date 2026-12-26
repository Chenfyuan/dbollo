# AI 配置：Prompt 与模型路由

[English](AI-CONFIG.en.md) · **简体中文**

2.0 新增两种命名空间格式，用来管理给模型用的配置：

- **`prompt`**：每个 key 是一段 Prompt 模板，可以用 `{{变量}}`。
- **`model-route`**：一段 JSON，写用哪个模型、参数、超时、降级模型和工具开关。

它们和其他命名空间一样有草稿、差异、灰度、审批、冻结、发布窗口、任意版本回滚、敏感配置加密、导出导入和审计。区别在于发布前多了针对 AI 配置的检查：Prompt 用到的变量必须声明过，模型路由的参数必须在合理范围内。不合格的配置和 Schema 不通过一样，发布不出去。

## 目录

- [新建](#新建)
- [prompt](#prompt)
- [model-route](#model-route)
- [在应用里读取](#在应用里读取)
- [版本标签](#版本标签)
- [模型 API Key 的到期提醒](#模型-api-key-的到期提醒)
- [公共命名空间和关联](#公共命名空间和关联)
- [接口](#接口)
- [升级和限制](#升级和限制)

## 新建

在应用页点「命名空间」，格式下方的「AI 配置」里选 `prompt` 或 `model-route`。也可以用接口：

```bash
curl -X POST http://localhost:8080/api/apps/ai-assistant/namespaces \
  -H 'Authorization: Bearer <openapi 令牌>' -H 'Content-Type: application/json' \
  -d '{"name":"prompts","format":"prompt","description":"客服 Prompt"}'
```

格式创建后不能修改。

## prompt

### 模板

每个 key 是一段模板，key 的写法和 properties 相同（字母、数字和 `_ . - : [ ] / @`）。模板里用 `{{name}}` 引用变量，用 `{{order.id}}` 取对象变量的字段，大括号里可以有空格。

```text
订单 {{order.id}} 的状态是 {{ order.status }}，预计 {{order.eta}} 送达。
```

- 变量名只能包含字母、数字和 `_`，不能以数字开头。
- 只认成对的 `{{` 和 `}}`。单独出现的 `{`、`}`、`}}` 都当普通文字，所以模板里可以直接写 JSON 示例。
- `{{` 没有对应的 `}}`、或者大括号里不是合法的变量名，都算语法错误，提示会写出第几行。

大菠萝只检查和下发模板原文，不负责填充变量。填充由应用自己做，用什么模板引擎都可以。

### 变量声明

变量在命名空间「设置」的「变量声明」里声明（就是其他格式填 JSON Schema 的地方）。写法是 JSON Schema 的顶层 `properties`，每个字段是一个变量：

```json
{
  "type": "object",
  "properties": {
    "userName": { "type": "string", "description": "用户称呼" },
    "order":    { "type": "object", "description": "订单，模板里用 {{order.id}}" }
  }
}
```

- 模板用到了没声明的变量，不能发布。提示会写明是哪个 key、缺哪些变量。
- `{{order.id}}` 只要求声明了 `order`，不检查对象里有没有 `id`。
- 没写变量声明时，用到任何变量都不能发布；不用变量的模板不受影响。
- 声明里只看变量名。`type`、`description` 这些写给同事看，发布时不检查变量的值（值是应用运行时才有的）。

### 敏感模板

和 properties 一样，单条模板可以标为敏感配置：加密存储，控制台默认隐藏，只下发给带 client 令牌的客户端。

### 差异

多行的值在差异里按行显示：只标出改动的行，离改动较远的不变内容折叠成 `⋯`。这一点对所有格式都生效。

## model-route

正文是一个 JSON 对象。发布前先按内置 Schema 检查：

| 字段 | 要求 | 说明 |
|------|------|------|
| `model` | 必填，非空字符串 | 主模型 |
| `provider` | 非空字符串 | 模型提供方，可选 |
| `temperature` | 0 到 2 之间的数字 | |
| `topP` | 0 到 1 之间的数字 | |
| `maxTokens` | 正整数 | |
| `timeoutMs` | 正整数 | 单位毫秒 |
| `fallbackModels` | 不重复的非空字符串列表，不能包含 `model` 本身 | 主模型失败时依次尝试 |
| `tools` | 不重复的非空字符串列表 | 允许调用的工具（工具白名单） |

其他字段不限制，可以按需要加，比如 `region`、`promptCache`。

```json
{
  "model": "large-model-v2",
  "temperature": 0.3,
  "maxTokens": 2048,
  "timeoutMs": 30000,
  "fallbackModels": ["small-model-v1"],
  "tools": ["order_lookup", "faq_search"]
}
```

命名空间设置里还可以写自己的 JSON Schema，它在内置 Schema 之后检查。比如只允许两个模型、限制最大 token：

```json
{
  "properties": {
    "model": { "enum": ["large-model-v2", "small-model-v1"] },
    "maxTokens": { "maximum": 4096 }
  }
}
```

## 在应用里读取

SDK 不用升级。

| 格式 | 读法 |
|------|------|
| `prompt` | 按 key 读，和 properties 一样：Go `client.Get("prompts", "order.summary")`，Java `getProperty("prompts", "order.summary")`，Node `get("prompts", "order.summary")`，Python `get("prompts", "order.summary")` |
| `model-route` | 取原文再按 JSON 解析：Go `client.Content("route")`，Java / Node `getContent("route")`，Python `get_content("route")` |

注意：

- Node、Python、Java SDK 的 `getContent` 对 `prompt` 命名空间返回空，请按 key 读取。
- Node、Python SDK 的 `getDocument` / `get_document` 只认 json 和 yaml，对 `model-route` 会报错，请用上面的 `getContent` 再解析。
- `flatten`、`as_dict` 和 Spring 属性源目前只展开 properties、json、yaml，这两种格式不会进入合并后的属性表。
- 直接调客户端接口时，`/v1/configs/...` 返回的 `format` 字段是 `prompt` 或 `model-route`；`/raw` 对 `model-route` 返回 `application/json`，对 `prompt` 返回 properties 文本。

## 版本标签

可以给发布版本打 `stable`、`canary` 这样的标签，客户端按标签取配置。标签适用于所有格式，不只是 AI 配置。

- 在「发布历史」里点某个版本的「打标签」。同名标签已存在时会从原来的版本挪过来。
- 标签名只能包含小写字母、数字、`_` 和 `-`，以字母开头，最长 32 个字符。
- 配置了标签的客户端读标签指向的版本，**不受灰度影响**；没配置标签、或者这个命名空间没有这个标签的客户端，照常读线上版本（有灰度时按灰度规则）。
- 把标签挪回旧版本，配置了这个标签的实例会立即收到推送、改读旧版本，这就是按标签回滚。
- 移动标签和发布一样受发布窗口、冻结限制（负责人可以紧急发布）。编辑者及以上可以移动和删除标签；**发布需要审批的命名空间只有负责人可以移动标签**，因为移动标签不走审批单。
- 每次移动都记审计（`release.tag`、`release.untag`），并发 `release.tag` Webhook，载荷的 `message` 是标签名。
- 集群没有发布过这个命名空间时会读 default 集群，标签也一样读 default 集群的。

SDK 里配置标签（一个客户端只跟一个标签，对它加载的所有命名空间生效）：

| SDK | 写法 |
|-----|------|
| Go | `dbollo.Options{..., Tag: "stable"}` |
| Java | `DbolloOptions.builder()....tag("stable")`；Spring Boot 用 `dbollo.tag=stable` |
| Node | `DbolloClient.start({ ..., tag: 'stable' })` |
| Python | `ClientOptions(..., tag="stable")` |
| HTTP | 拉取、长轮询、SSE 都加 `?tag=stable`；不合法的标签名会被忽略 |

返回的配置里 `tag` 字段写着是哪个标签选中的版本。

接口：`GET .../namespaces/{ns}/tags` 列出标签，`PUT .../tags/{tag}`（请求体 `{"releaseId": 12, "comment": "..."}`）创建或移动，`DELETE .../tags/{tag}` 删除。

限制：导出导入只带当前版本，不带历史版本，所以标签不会导出，导入后需要重新打。

## 模型 API Key 的到期提醒

各家模型的 API Key 照常作为**敏感配置**存放：加密存储、控制台打码、查看留痕、只下发给带 client 令牌的客户端。2.0 新增的是到期和轮换记录：

- 编辑一条敏感配置时可以填「到期时间」和「提前提醒」天数（默认 14 天）。只有敏感配置能设置到期时间。
- 配置列表里这条 key 下面显示「N 天后到期」，进入提醒期变成黄色，过期后变成红色。
- 概览页列出你有权限的应用里所有快到期和已过期的敏感配置，点击直接跳到对应命名空间。
- 进入提醒期时发一次 `secret.expiring` Webhook，到期时发一次 `secret.expired`。载荷里有 `key` 和 `message`，**不带值**。多副本时由主节点发送，每个阶段只发一次；重新设置到期时间后重新计算。
- 每次写入新的值都记为一次轮换（时间和操作人），鼠标停在到期标签上可以看到。保持原值不变的保存不算轮换。
- 删除这条配置，或取消敏感标记，会一并删除到期记录。

接口：`PUT .../namespaces/{ns}/items/{key}/expiry`（请求体 `{"expiresAt": "2027-01-31", "remindDays": 14}`，`expiresAt` 为空表示清除），`GET /api/secrets/expiring` 列出快到期和已过期的敏感配置。

到期记录存在草稿项上，不随发布走：回滚、导出导入都不会带上到期时间，导入后需要重新设置。

## 公共命名空间和关联

两种格式都可以设为公共命名空间，让多个应用关联：

- `prompt`：按 key 覆盖，和 properties 相同。关联方写的模板可以用本应用和公共命名空间两边声明的变量。
- `model-route`：和 JSON 一样深度合并，对象逐层合并，数组整体替换。合并后的结果要通过内置 Schema 和公共命名空间的 Schema。

## 接口

不需要新接口，现有接口直接支持新格式：

- 新建命名空间：`POST /api/apps/{app}/namespaces`，`format` 填 `prompt` 或 `model-route`
- 修改变量声明：`PUT /api/apps/{app}/namespaces/{ns}`，变量声明放在 `schema` 字段
- 编辑前检查：`POST /api/schema/check`，`format` 填新格式即可

## 升级和限制

- 旧版本副本不认识这两种格式，会把 `prompt` 当成整篇文档。多副本滚动升级时，请所有副本都升级后再创建这两种命名空间。
- 从 Apollo 导入时没有对应的格式，Apollo 里的 Prompt 会按原格式导入。需要的话导入后新建 `prompt` 命名空间，把内容搬过去。
- 大菠萝不调用模型，也不填充模板。按效果灰度、评测关卡、额度上限是 2.0 后续条目，见[路线图](ROADMAP.md)。

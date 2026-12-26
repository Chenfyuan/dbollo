# 更新日志

本项目遵循[语义化版本](https://semver.org/lang/zh-CN/)。

## [未发布]

### 新增

- **AI 命名空间类型 `prompt` 和 `model-route`**（路线图 A1）。照常有草稿、差异、灰度、审批、冻结和任意版本回滚
  - `prompt`：每个 key 是一段 Prompt 模板，可以用 `{{变量}}`、`{{对象.字段}}`。变量在命名空间设置的「变量声明」里声明（JSON Schema 的顶层 `properties`，每个字段是一个变量），模板语法有误或用到未声明的变量都不能发布。可以设为敏感配置、做公共命名空间；关联方两边声明的变量都能用
  - `model-route`：模型路由 JSON，发布前先按内置 Schema 检查：`model` 必填，`temperature` 0–2，`topP` 0–1，`maxTokens`、`timeoutMs` 为正整数，`fallbackModels`、`tools` 为不重复的字符串列表且降级模型不能和 `model` 相同；其他字段不限制。命名空间自己的 Schema 在内置 Schema 之后再检查。`/raw` 接口按 `application/json` 返回
- 控制台差异视图对多行的值按行显示改动，未改动的长段落折叠
- JSON Schema 校验的报错改成中文，比如「不能大于 2，实际是 2.5」「缺少必填字段 mode」（原来是 `maximum: got 2.5, want 2` 这样的英文）。少见的校验规则仍是英文
- 用法见 [docs/AI-CONFIG.md](docs/AI-CONFIG.md)
- **版本标签**（路线图 A2）：可以给发布版本打 `stable`、`canary` 等标签，SDK 新增 `tag` 选项（Go `Tag`、Java `tag()` / `dbollo.tag`、Node `tag`、Python `tag`），HTTP 客户端接口加 `?tag=`。配置了标签的客户端读标签指向的版本，不受灰度影响；把标签挪回旧版本就是回滚。移动标签受发布窗口和冻结限制，需要审批的命名空间只有负责人可以移动。新接口 `GET/PUT/DELETE .../namespaces/{ns}/tags[/{tag}]`，新 Webhook 事件 `release.tag`，新审计 `release.tag`、`release.untag`。见 [docs/AI-CONFIG.md](docs/AI-CONFIG.md#版本标签)
- **敏感配置到期提醒**（路线图 K1）：敏感配置可以设置到期时间和提前提醒天数，配置列表显示剩余天数，概览页列出快到期和已过期的项；进入提醒期和到期时各发一次 `secret.expiring` / `secret.expired` Webhook（载荷有 `key`，不带值）。每次写入新值记为一次轮换。新接口 `PUT .../items/{key}/expiry`、`GET /api/secrets/expiring`。见 [docs/AI-CONFIG.md](docs/AI-CONFIG.md#模型-api-key-的到期提醒)
- **按 key 的修改历史**（路线图 T1）：配置列表每一行新增「来源与修改历史」按钮（只读角色也能看），列出改过这个 key 的发布：新增 / 修改 / 删除、旧值和新值、发布人、时间，经过审批的还有审批人；灰度版本和它所基于的线上版本比较。敏感值打码。新接口 `GET .../items/{key}/history`
- **解释这个值**（路线图 M2）：同一个对话框和新接口 `GET .../items/{key}/explain` 说明客户端拿到的值从哪里来（本命名空间、公共命名空间、本应用的覆盖、文档合并、default 集群回退），以及进行中的灰度、版本标签、未发布草稿会让哪些实例看到不同的值
- MCP 新增两个只读工具 `explain_value`、`get_key_history`，共 15 个工具
- **Agent 改草稿**（路线图 M3）：新令牌权限 `mcp:draft`，只能读配置、改草稿、提交发布申请，服务端按白名单拒绝其他写操作（403，`agent_not_allowed`）；它的发布一律变成发布申请，要由人审批，不能紧急发布、审批、回滚，也看不到敏感值明文；审计里记为 `agent:令牌名`，控制台显示「Agent」标签。`dbollo mcp --drafts` 增加 `set_draft_item`、`delete_draft_item`、`discard_draft`、`submit_change_request` 四个工具，默认仍然只读。见 [docs/MCP.md](docs/MCP.md#让-agent-改草稿--drafts)

### 修复

- 文档类命名空间（json、yaml、text、model-route）的编辑器刚打开时会先显示「检查通过」，约 0.4 秒后才显示真实结果；现在检查完成前显示「正在检查…」

### 升级说明

- SDK 不用升级：`prompt` 命名空间按 key 读取（和 properties 一样的接口拿到模板原文），`model-route` 用读取 JSON 文档的接口。Go、Java、Node、Python SDK 的 `flatten` / Spring 属性源目前只展开 properties、json、yaml，这两种格式不会进入合并后的属性表
- 新增 `release_tags`、`secret_expiry` 表，启动时自动创建，旧数据不用迁移。旧版本副本不认识标签：滚动升级期间经旧副本的客户端会忽略 `?tag=`，照常拿线上版本
- 旧版本副本不认识这两种格式，会把 `prompt` 当成整篇文档：经旧副本编辑 `prompt` 命名空间会写成单个 `content` 项，发布时也不检查变量。多副本滚动升级时，请所有副本都升级后再创建这两种命名空间

## [1.4.0] - 2026-12-25

### 新增

- **指标门禁**：灰度期间按 Prometheus 查询或 Alertmanager 告警定时判定，连续失败自动撤销灰度（或暂停）。没有数据、来源不可达、查询写错都算“不确定”，不放量也不撤销。门禁按命名空间 + 环境配置，只有应用负责人能改；查询里可以用 `{{grayIDs}}`、`{{stableIDs}}` 等变量区分灰度组和其余实例。见 [docs/GATES.md](docs/GATES.md)
- **渐进式自动灰度**：按步长（默认 1% → 10% → 50% → 100%）自动放量，每步观察期内判定通过才进入下一步，最后一步自动全量。持续拿不到指标会暂停交给人；发布窗口外和冻结期间不放量；人工改规则会暂停，人工全量 / 撤销会结束。需要审批的命名空间只有负责人可以开启
- 新参数 `-trusted-origins` / `DBOLLO_TRUSTED_ORIGINS`；单点登录新选项 `linkProviders`、`shortGroupNames`、`allowUnverifiedEmail`，见 [docs/SSO.md](docs/SSO.md)
- 新参数 `-prometheus-url` / `DBOLLO_PROMETHEUS_URL`、`-metric-sources` / `DBOLLO_METRIC_SOURCES`；新令牌权限 `alerts`（只能调 `POST /api/alerts`）；新 Webhook 事件 `release.gate-fail`、`release.rollout-start`、`-step`、`-done`、`-paused`、`-resumed`、`-stopped`，载荷新增 `percent`、`message`；新指标 `dbollo_gate_evaluations_total{result}`、`dbollo_gate_aborts_total`

### 安全修复

以下九条来自 2026-12-25 的安全检查（3 条高危、6 条中危），每条都加了在旧代码上会失败的回归测试。除了单点登录声明校验一条取决于具体的身份系统，其余都在本机复现过。

高危：

- **告警令牌和 Open API 令牌能读出敏感配置明文。** 客户端接口 `/v1/*` 认令牌时不看权限，`alerts`、`openapi:read`、`openapi:write` 令牌拿去拉配置，敏感值全部解密返回。现在客户端接口只认 `client` 令牌，其他权限的令牌按无效令牌处理
- **环境同步能绕过受保护环境。** 编辑者在 PRO 只能看、不能查看敏感值，但把 PRO 同步到 DEV 后能在 DEV 查看明文。现在同步的键里有敏感配置时，要在源环境有查看敏感值的权限（编辑者及以上），否则整次拒绝，错误里列出这些键。控制台的同步本来就不选敏感配置，不受影响
- **单点登录回调地址可伪造，CAS 账号可被接管。** 没配 `publicUrl` 时，回调地址和 CAS 的 service 由请求的 `Host` / `X-Forwarded-Host` 拼出，攻击者把伪造的登录链接发给已登录 CAS 的用户，就能拿到 ticket 回放登录，管理员也一样。现在配了 OIDC、OAuth2 或 CAS 就必须填 `publicUrl`，回调地址不再读这两个头

中危：

- **跨站请求伪造能建出管理员。** 管理接口不检查请求来源，`text/plain` 的请求体也按 JSON 解析，唯一的防线是会话 Cookie 的 `SameSite=Strict`，而同一主域下的兄弟子域（比如被挂了脚本的 `wiki.corp.example`）算同站，照样带 Cookie。实测管理员浏览这样的页面就会被建一个攻击者知道密码的管理员。现在所有写请求按浏览器的 `Sec-Fetch-Site`（没有时比对 `Origin` 和 `Host`）拒绝别的来源，返回 403；带会话 Cookie 的写请求有请求体时必须是 `Content-Type: application/json`，否则返回 415。不带浏览器标头的脚本、用令牌的请求不受来源检查影响。所有响应另加 `X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Content-Security-Policy: frame-ancestors 'none'` 和 `Referrer-Policy: same-origin`
- **导入接口的密钥派生参数由请求自己定，而且在权限检查前就开算。** 任何登录用户甚至只读令牌都能提交一个参数调到上限的导出文件，一次请求耗时 23 秒、占内存 2 GB 多，几个并发就能耗尽副本内存。现在只接受 Dbollo 导出时用的那组参数（N=32768、r=8、p=1，约 0.1 秒、32 MB）；导入人至少能写入文件里的一个应用（已有应用要编辑者及以上，或能新建的应用）才开始派生密钥，否则直接 403；每个副本同时最多派生两个
- **数据库里的密文粘贴进自己的应用就能读回明文。** 服务端写入时遇到 `enc:` 开头的输入原样存下，读取时对所有值都尝试解密，所以拿到数据库备份的人，用任意一个控制台账号（单点登录默认自动建号）把别人的密文粘贴成配置项，就能通过查看、客户端拉取或导出拿回明文。现在只解密标为敏感的项，用户输入一律重新加密，粘贴的密文原样当文字处理。把应用、环境、key 写进密文附加数据的根治方案要重新加密全部旧值，计划随后做，见 [docs/KEYS.md](docs/KEYS.md#测试情况与限制)
- **多个单点登录方式时，另一个身份源的同名用户能接管账号。** 账号只按用户名匹配，B 身份源里叫 `alice` 的人能直接登进 A 身份源建的 `alice`，管理员身份也一起拿到；在能自助注册或自己改昵称的 OAuth2 站点上，任何人都能把名字改成管理员的。现在单点登录账号只接受建它的那个登录方式，其他登录方式要在配置里写 `linkProviders` 明确关联；关联登录不再把账号的来源改成最后一次用的登录方式
- **组名按短名匹配，任何同名组都能拿到管理员。** `cn=dbollo-admins,ou=任意,...`、`/任意路径/dbollo-admins` 都被当成 `dbollo-admins`，用于管理员组、允许登录组和角色映射。在普通用户能建组的身份系统上（Keycloak 子组、AD 委派的 OU），自己建一个同名组就成了 Dbollo 管理员。现在按完整的 DN 或路径匹配；新选项 `shortGroupNames: true` 恢复短名匹配，只建议在只有管理员能建组的身份系统上用
- **单点登录不校验身份声明。** 用邮箱作用户名时不看 `email_verified`；OIDC 用户信息没有 `sub` 也接受。现在 OIDC 用 `email` 作用户名时要求 `email_verified` 为 `true`（OAuth2 只在明确为 `false` 时拒绝，因为多数 OAuth2 服务不发这个字段），新选项 `allowUnverifiedEmail: true` 可以放开；ID Token 和用户信息都必须带 `sub`，且两者一致。默认用户名声明仍是 `preferred_username`，改默认值会让已有账号全部改名，所以没有改；[docs/SSO.md](docs/SSO.md#oidc) 写明了它可能被用户修改、该怎么选

### 升级说明

- **配了 OIDC、OAuth2 或 CAS 登录时必须设置 `publicUrl`。** 没设的话服务端拒绝启动，日志写明缺哪一项。填用户在浏览器里打开的控制台地址（反向代理对外的地址），所有副本相同，见 [docs/SSO.md](docs/SSO.md)。只用 LDAP 的不受影响
- **SDK 和其他客户端只能用 `client` 令牌。** 原来拿 Open API 令牌或告警令牌拉配置的程序，强制模式下会收到 401，其他模式下拿不到敏感值。请在「应用设置 → 访问令牌」为它们创建 client 令牌
- **用接口同步敏感配置要有源环境的编辑权限。** 脚本里用 `POST /api/sync` 从受保护环境同步敏感键的账号或令牌，需要负责人授予源环境编辑权限，或者只同步其余的键
- **配了多个单点登录方式时，账号只接受建它的那个登录方式。** 原来同一个人轮流用两个登录方式的，升级后用另一个登录方式会被拒绝，提示写明账号属于哪个身份源。确认两边是同一批人时，在那个登录方式上配置 `linkProviders: [原身份源 id]`；要双向都能登录，两边都配。注意 1.3 及以前每次登录会把账号的来源改成最后一次用的登录方式，所以账号现在属于谁，以“用户与环境”里显示的为准
- **组规则按完整名字匹配。** 身份系统发来的组是 DN 或路径时（AD / LDAP 的 `memberOf`、Keycloak 打开了 Full group path），`adminGroups`、`allowedGroups`、`roles` 里只写了短名的规则不再命中：配了 `adminGroups` 的，管理员会在下次登录时被取消；配了 `allowedGroups` 的，用户会被拒绝登录。升级前请把规则改成完整的 DN 或路径（不区分大小写）；只有管理员能建组的身份系统，也可以设 `shortGroupNames: true` 保持原来的行为。LDAP 按 `groupBaseDN` 搜到的组，`groupNameAttribute`（默认 `cn`）的值仍然算组名，不受影响
- **OIDC 用 `email` 作用户名时，身份系统必须确认过邮箱。** ID Token 或用户信息里 `email_verified` 不是 `true` 的会被拒绝登录。身份系统不发这个声明、又确认邮箱由管理员维护时，设 `allowUnverifiedEmail: true`。用户信息接口不返回 `sub` 的身份系统（不符合 OIDC 规范）会登录失败
- **用登录会话调接口的脚本要带 `Content-Type: application/json`。** 带会话 Cookie 的写请求不是 JSON 会收到 415（比如 `curl -b cookies -d '{...}'` 默认是表单类型，要加 `-H 'Content-Type: application/json'`）。用 Open API 令牌的脚本、`dbollo export` / `import` 命令、SDK 都不受影响。浏览器从别的来源发来的写请求一律 403；反向代理改写了 `Host`、而用户的浏览器又不发 `Sec-Fetch-Site` 时（2023 年以前的浏览器），把控制台地址加到 `-trusted-origins` / `DBOLLO_TRUSTED_ORIGINS`，配了 `publicUrl` 的会自动信任它
- **导入只接受 Dbollo 自己导出的密钥参数。** 改过 `secrets.kdf` 参数的导出文件会被拒绝；1.3 导出的文件不受影响。用应用令牌、只读账号或非成员账号带口令导入，现在直接返回 403，不再返回一份全是失败的报告
- **非敏感配置项里 `enc:` 开头的值不再被解密。** 正常使用不会出现这种数据（取消敏感标记时会存成明文）；只有直接改过数据库、把密文写进非敏感项的，升级后客户端会读到 `enc:` 原文
- 新增 `metric_gates`、`rollouts`、`gate_evals`、`gate_alerts` 四张表，启动时自动创建，旧数据不用迁移。不配置指标来源、不启用门禁时，行为和 1.3 完全一样
- 多副本滚动升级时，旧版本副本不认识门禁：它当主节点期间不做判定，经它手动改灰度规则也不会暂停自动放量。建议所有副本都升级后再开启门禁

### 文档

- 镜像、Kubernetes 清单和 SDK 文档里的版本号更新到 1.4.0；README 的“从 1.3 升级”一节列出这次所有要改配置的地方

## [1.3.0] - 2026-12-23

### 升级说明

从 1.2 升级时，下面三项可能要改配置（README 的“从 1.2 升级”一节有同样的说明）：

- **Kubernetes 探针要改。** 就绪探针改用 `/readyz`，存活探针改用 `/livez`（仓库里的 `deploy/kubernetes/dbollo.yaml` 已改好）。`/healthz` 保留，行为和 `/readyz` 相同：数据库断开时不再返回 503。原来靠 `/healthz` 发现数据库故障的，请改为对新指标 `dbollo_db_up` 告警
- **放在负载均衡或反向代理后面时要配 `DBOLLO_TRUSTED_PROXIES`。** 默认只信任本机发来的 `X-Forwarded-For`。不配的话，所有用户在登录限流里共用代理的地址，30 次输错就会让经这个代理的登录都被限流 15 分钟；服务端日志会提示哪个地址发来了转发头但没被信任
- **投递到内网的 Webhook 要放行。** Webhook 默认只能投递到公网地址；已有的指向内网、本机的 Webhook 升级后投递会失败，失败原因写明被拦截。请用 `DBOLLO_WEBHOOK_ALLOW` 放行接收方所在网段

### 修复

- 数据库断开时，按自带 K8s 清单部署的副本会被全部摘掉、随后被反复重启：`/healthz` 每次都 ping 数据库，就绪和存活探针又都指向它。现在拆成 `/livez`（进程在响应即可）和 `/readyz`（只在启动等数据库和下线时 503），数据库断开时副本继续用内存里的配置服务；探针返回体只给出 `db: up / down`，不再把数据库用户名、库名、地址返回给不需要登录的调用方。新指标 `dbollo_db_up`
- 数据库连不上时新副本直接退出：现在先监听端口（`/livez` 200、`/readyz` 503），带退避和随机抖动重试连接（1 秒起、最长 30 秒），`-db-wait` / `DBOLLO_DB_WAIT` 可设上限，默认一直等
- SDK 收到变更通知后重新拉取，有两种情况会让客户端一直停在旧配置、还显示已连接：拉取失败（请求正好落在刚挂掉的副本上），或者拉取落在还没得知这次发布的副本上（副本之间约 100 毫秒同步一次），拿回的还是旧版本。审查实测 1500 个 Go SDK 客户端里有 247 个这样，复跑时为 296 个，其中大部分是第二种情况。现在四个 SDK 都会核对通知里的版本号：拉取失败或拿回的仍是旧版本时，间隔 200、400 毫秒再试两次，仍不行就断开重连，服务端看到旧版本号会重新通知。修复后同样的演练 1500 个客户端 2 秒内全部收到。Java、Python、Node.js SDK 原来遇到第二种情况要等 5 分钟兜底拉取才自愈，Go SDK 原来两种情况都不会自愈
  - Go SDK 另外新增 `Options.RefreshInterval`（默认 5 分钟，负数关闭）定时兜底拉取，和其他三个 SDK 一致；重连等待加最多 20% 的随机抖动
- 登录限流取 `X-Forwarded-For` 的第一个值，客户端换着写就能无限次猜密码。现在只有 `-trusted-proxies` / `DBOLLO_TRUSTED_PROXIES` 里的代理发来的转发头才算数，并从右往左取第一个不可信的地址；另外每个副本每秒最多校验 20 次密码（突发 40），超出返回 429，防止密码校验耗光 CPU。灰度规则用的客户端地址同样改为按可信代理取（SDK 主动声明的 `ip` 参数仍然有效）
- 应用负责人可以把 Webhook 指向本机、内网或云元数据地址，让服务端去访问并在投递记录里看到返回内容。现在默认只能投递到公网地址，建 Webhook 时和建立连接时都检查（防 DNS 重绑定），不跟随重定向；内网接收方用 `-webhook-allow` / `DBOLLO_WEBHOOK_ALLOW` 放行；接收方返回的内容只有管理员能看到

### 新增参数

- `-trusted-proxies` / `DBOLLO_TRUSTED_PROXIES`、`-webhook-allow` / `DBOLLO_WEBHOOK_ALLOW`、`-db-wait` / `DBOLLO_DB_WAIT`；新接口 `GET /livez`、`GET /readyz`；新指标 `dbollo_db_up`；Go SDK `Options.RefreshInterval`

### 新增

- Docker Hub 镜像页的介绍和简短描述：`docs/DOCKERHUB.md` 推到 main 时由新的 Docker Hub description 工作流自动同步
- 导出导入（逻辑备份）：按应用、按环境把配置导出成一个带格式版本号的 JSON 文件，导入到同一套或另一套 Dbollo，用于误删一个应用后找回、搬迁到新集群和灾备。导出内容包括应用、命名空间（格式、Schema、审批、公共与关联）、各环境各集群的当前发布版本和备注、可选的未发布草稿、成员和环境授权、发布窗口；令牌、Webhook、发布历史、灰度、审批记录、会话和审计日志不导出。说明和恢复演练步骤见 [docs/BACKUP.md](docs/BACKUP.md)（英文版 `docs/BACKUP.en.md`）
  - 敏感配置默认只导出 key 和标记，不导出值；提供至少 12 个字符的口令时，每个值用 scrypt 派生的密钥做 AES-256-GCM 加密，绑定所在位置，导入时由目标实例用自己的数据密钥重新加密。导出敏感值需要在那个环境有编辑权限
  - 导入先对照目标实例做计划：可以只预演；已有不同内容时按 `skip`（默认）、`overwrite` 或 `fail` 处理，`fail` 有冲突就整体不写入；重复导入不会产生多余改动和发布版本。默认只写入草稿，`--publish` 时走正常的发布流程：需要审批的命名空间提交发布申请，发布窗口外、冻结中、灰度进行中时留在草稿里，不提供紧急发布；不会改格式、不会放宽审批要求、不会把公共命名空间改成私有、不会改已有应用的客户端鉴权模式，成员只加不删。每一步都按导入人的权限检查（受保护环境同样适用），每个应用记一条 `app.export` / `app.import` 审计
  - 新命令 `dbollo export`、`dbollo import`（`--dry-run`、`--conflict`、`--publish`、`--app`、`--env`、`--env-map`、`--skip-members`、`--skip-policies`、`--report`），用户名密码或 Open API 令牌登录，口令从 `DBOLLO_EXPORT_PASSPHRASE` 或 `--passphrase-file` 读取
  - 新接口 `POST /api/export`、`POST /api/import`
  - 控制台：应用设置新增“备份与迁移”页导出，侧边栏新增“导入配置”页，选择文件后先预演再导入
  - 跨实例往返测试：用真实进程导出、删除应用、恢复，再迁到另一套主密钥不同的实例，核对客户端拿到的配置一致；在 SQLite、MySQL、PostgreSQL 上随 CI 运行

### 文档

- 更正版本号：信封加密、账号管理和按环境授权、单点登录都是 1.2.0 发布的，原来的文档和日志把升级前的版本写成了 1.2、把这些功能写成了 1.3。README 和 docs/KEYS.md 里原来的“从 1.2 升级”改为“从 1.1 升级”；服务端拒绝启动时的提示改为“Dbollo 1.1 or earlier”
- 镜像、Kubernetes 清单和 SDK 文档里的版本号更新到 1.3.0；SDK 文档写明 Maven Central、PyPI、npm 暂未上架

## [1.2.0] - 2026-12-21

这一节也包含 v1.1.0 的改动：v1.1.0 只发布了各平台的二进制包，没有单独整理更新日志。

### 升级说明

- 敏感配置改为信封加密（见下文）。升级不需要停服、不重写数据：第一个启动的新版本副本把原来的主密钥导入为数据密钥 0，导入前会先用它解开一个现有敏感值核对。第一次轮换前写入格式不变，新旧版本副本可以混跑、可以回退
- **所有副本都升级后再做第一次密钥轮换**：轮换后会写入旧版本读不了的 `enc:v2:` 值，所以轮换同时把集群密钥指纹改为 `keyring`，旧版本副本此后拒绝启动；轮换后不能再回退
- 升级的同时想改用 Vault 或 KMS：设 `-kms`，并保留原来的 `DBOLLO_MASTER_KEY`（或 `-master-key-file`、`data/master.key`）至少启动一次。完整步骤见 [docs/KEYS.md](docs/KEYS.md#从-11-升级)

### 新增

- 单点登录：支持 OIDC（Keycloak、Okta、Azure AD 等）、纯 OAuth 2.0、CAS 2.0 / 3.0 和 LDAP / Active Directory，可同时配置多个，配置写在 `-auth-config` / `DBOLLO_AUTH_CONFIG` 指定的 YAML 文件里，密钥可写成 `${环境变量}`。首次登录自动建号；`adminGroups` 把组映射为管理员，`roles` / `defaultRoles` 把组映射为应用角色（`*` 表示所有应用），每次登录同步，控制台手动设置的角色优先、不会让应用失去最后一位负责人；`allowedGroups` 限制谁能登录。OIDC / OAuth2 使用授权码 + PKCE + state，OIDC 校验 nonce 和签名；CAS 的 service 地址带 state；退出时同时结束 OIDC / CAS 的会话。同名的本地账号默认不会被接管（`linkLocalUsers` 可开启），本地管理员不会被组规则降级。`passwordLogin: all | admins | off` 控制谁还能用 Dbollo 密码登录，`admins` 时登录页把密码表单收在“管理员用 Dbollo 密码登录”后面。新接口 `GET /api/auth/methods`、`GET /api/auth/{id}/login`、`GET /api/auth/{id}/callback`、`POST /api/auth/{id}/login`（LDAP）；`POST /api/logout` 在需要时返回 `redirect`。用户表和应用成员表新增 `source` 列（SQLite、MySQL、PostgreSQL 自动迁移）。说明见 [docs/SSO.md](docs/SSO.md)（英文版 `docs/SSO.en.md`）
- `deploy/sso-dev`：用 Docker 起 Keycloak、Apereo CAS 和 OpenLDAP，`run.sh` 像浏览器一样走完登录、映射、退出和各种拒绝情况，共 30 项检查；CI 新增对应任务
- 控制台：登录页按配置列出单点登录按钮和 LDAP 表单；单点登录账号在“账号设置”里不显示改密码，“用户与环境”里标出登录来源
- 只读 MCP 服务器：新命令 `dbollo mcp`，让 Claude Desktop、Claude Code、Cursor、VS Code 等 AI 助手查询应用、环境、命名空间、当前配置、发布记录、版本差异、环境对比、搜索、变更历史和审批申请，共 13 个工具，全部只读，没有任何写入或发布工具，内部 HTTP 客户端只放行 GET。支持 stdio（`DBOLLO_TOKEN` 或 `DBOLLO_USER` + `DBOLLO_PASSWORD`）和 Streamable HTTP（`--http`，不保存凭证，每个请求用自己带的 Open API 令牌，权限跟着令牌走）。敏感配置由服务端打码，另外按键名（password、secret、token 等）、配置文本和 URL 里的密码再打一层码（`--redact-keys` 调整）。接入文档见 [docs/MCP.md](docs/MCP.md)（英文版 `docs/MCP.en.md`）
- 客户端鉴权分三种模式：强制（`enforce`，无有效令牌返回 401）、观察（`warn`，照常返回非敏感配置，但响应带 `X-Dbollo-Auth-Warning`、实例在控制台标为“未带令牌”）、关闭（`off`）。新参数 `-client-auth-default` / `DBOLLO_CLIENT_AUTH_DEFAULT`（新应用的默认模式，默认 `enforce`）和 `-client-auth-min` / `DBOLLO_CLIENT_AUTH_MIN`（所有应用的最低模式，默认 `off`）。见[客户端鉴权指南](docs/CLIENT-AUTH.md)
- 控制台：新建应用时选择客户端鉴权模式（预选服务端默认值，创建后直接打开访问令牌页）；应用卡片显示“客户端鉴权 / 鉴权观察中 / 未开启鉴权”；首页提示还没强制鉴权的应用并可只看这些；应用设置显示没带令牌的在线实例数，改成强制前若还有这样的实例会先确认；实例列表标出“未带令牌”；访问令牌页在应用要求令牌却还没有 client 令牌时提醒；接入指南的 curl 示例带上令牌
- 应用接口新增 `clientAuthMode`、`clientAuthEffective`、`anonymousClients`；`/api/overview` 新增 `clientAuth`、`appsWithoutAuth`、`anonymousInstances`；实例列表新增 `anonymous`；新指标 `dbollo_client_unauthenticated_total`、`dbollo_client_rejected_total`
- `dbollo import-apollo --client-auth enforce|warn|off`：新建应用的客户端鉴权模式（默认跟随服务端）；新建的应用要求令牌时，导入结果提醒先创建 client 令牌
- 四个 SDK 识别观察模式的 `X-Dbollo-Auth-Warning` 头并在日志里提醒一次；令牌被拒而改用本地缓存启动时，日志写明是令牌问题。Go SDK 新增 `dbollo.ErrUnauthorized`
- 账号管理：管理员可以停用 / 启用、删除用户，重置密码（自己设置或自动生成、只显示一次，可要求下次登录修改），解除登录锁定。停用和删除立即让对方在所有副本上退出登录；删除是软删除，名字保留在审计、发布和审批记录里，不能再分配给别人，应用唯一的负责人要先交接，最后一个可用管理员不能停用或删除。新接口见 docs/DESIGN.md 9.2；审计记为 `user.disable`、`user.enable`、`user.delete`、`user.reset_password`、`user.unlock`、`user.lock`
- 登录锁定：连续输错密码 5 次锁定 15 分钟（`DBOLLO_LOGIN_MAX_FAILURES`、`DBOLLO_LOGIN_LOCK_MINUTES`），计数存在数据库里，多副本共享；锁定时返回 429 和 `Retry-After`。每个副本另外限制同一地址反复失败
- 按环境授权：负责人可以给成员在某个环境单独设置编辑者或只读，替代应用角色；控制台“成员与权限”显示每人在各环境的实际权限，点“调整”修改。`GET /api/apps/{app}` 返回当前用户在各环境的角色。管理员可以在“用户与环境”里修改环境描述和是否受保护（`PUT /api/envs/{env}`）
- 用户列表显示状态（正常、已停用、已锁定、待改密码）和最近登录时间；创建用户时可以留空密码自动生成，并可要求首次登录修改
- `dbollo reset-password`：所有管理员都进不来时，直接在数据库里重置密码，打印一次性密码，并启用、解锁账号
- 密钥管理（[docs/KEYS.md](docs/KEYS.md)，英文版 `docs/KEYS.en.md`）：敏感配置改为信封加密，配置值用带版本的数据密钥加密，数据密钥由主密钥包装后存在数据库里
  - 在线轮换：`dbollo keys rotate` 或 `POST /api/admin/keys/rotate`，副本在 `DBOLLO_KEY_REFRESH`（默认 10 秒）内切到新密钥；宽限期后主节点分批重新加密草稿、全部历史发布、发布申请和定时发布快照，进度存库、可中断续跑、不覆盖并发修改；完成后 `dbollo keys destroy` 销毁旧密钥（还有值在用时拒绝）。轮换不影响客户端拉取，发布 checksum 不变，控制台会话在旧密钥销毁前保持有效
  - 主密钥可放在 HashiCorp Vault（Transit，或 KV v2 里的密钥；令牌、令牌文件、AppRole、Kubernetes 认证）或 AWS KMS（带加密上下文；默认凭证链，可指定终端节点）：`-kms` / `DBOLLO_KMS`。本地主密钥照常支持
  - 更换主密钥只重新包装数据密钥：`-previous-kms`、`dbollo keys rewrap`、`dbollo keys prune-wraps`
  - 离线恢复密钥：`dbollo keys gen-recovery-key` 生成 RSA-4096 密钥对，`-recovery-public-key` 让每把数据密钥多一份包装，主密钥丢失时用私钥找回
  - `dbollo keys status` 查看数据密钥、包装、重新加密进度和每把密钥加密的值数；`GET /api/admin/keys`；审计 `key.rotate`
  - `scripts/keys-e2e.py`：用真实进程、PostgreSQL、Vault 和 LocalStack 走一遍从 1.1 升级、三副本在线轮换、迁到 KMS 和用恢复密钥找回；CI 新增 `keys` 任务，对真实 Vault 与 LocalStack KMS 测试
- 发布到公开仓库：新的 Publish 工作流在推送 `vX.Y.Z` 标签时先跑完整 CI，再把 Java SDK 发到 Maven Central（`io.github.chenfyuan.dbollo:dbollo-client`、`dbollo-spring-boot-starter`，带 javadoc、源码包和 GPG 签名）、Python SDK 发到 PyPI（`dbollo`，Trusted Publishing）、Node.js SDK 发到 npm（`dbollo`，带 provenance），并把 linux/amd64 + linux/arm64 镜像推到 `ghcr.io/chenfyuan/dbollo`（`X.Y.Z`、`X.Y`、`latest`；配置后可同时推 Docker Hub）。SDK 版本号取自标签；手动运行默认演练、不上传；重跑时已发布的部分自动跳过。账号配置见 [docs/PUBLISHING.md](docs/PUBLISHING.md)。某个仓库还没配好时自动跳过，不影响其他部分，Release 说明末尾会列出这次发了哪些、跳过了哪些，配好后手动运行 Publish 工作流即可补发同一版本
- `scripts/set-sdk-version.sh`：一次改好三个 SDK 的版本号
- Dockerfile 在构建机架构上交叉编译，多架构镜像不再模拟整个构建；镜像带 OCI 来源标签
- Kubernetes 清单默认使用 `ghcr.io/chenfyuan/dbollo` 镜像
- 拉取性能：`/v1/configs/...`（含 `/raw`）按发布版本缓存编码好的响应和 ETag，不再每次请求都重新合并公共层、解密和 JSON 编码；304 也不再先合并再比较。发布、回滚、灰度变化等让命名空间缓存失效的操作会一起丢弃这些响应，多副本下随事件表同步失效。同一台机器上每次拉取的服务端 CPU 从约 60 µs 降到约 20 µs，接近裸 `net/http`（见 [docs/BENCHMARK.md](docs/BENCHMARK.md) 3.3 节）；返回内容逐字节不变。新增 `go test -bench Fetch` 基准
- 从 Apollo 导入：新命令 `dbollo import-apollo`，把 Apollo 的应用、环境、集群、命名空间（含公共命名空间与关联）和最新有效发布导入 Dbollo，配置项注释一起带过来。可通过 Open API、直读各环境 ConfigDB（只读账号即可）或快照文件读取 Apollo；支持 `--dry-run` 预览、重复执行只同步变化、`--apps` / `--envs` 部分导入、`--app-map` / `--env-map` 改名、`--secret-keys` 设为敏感配置、`--export` 导出快照、`--report` 输出 JSON 报告。Dbollo 里有未发布草稿的命名空间默认跳过，开启审批的命名空间提交发布申请
- 新接口 `PUT /api/apps/{app}/envs/{env}/clusters/{cluster}/namespaces/{ns}/items`：在一个事务里把草稿整体替换为给定的配置项（含注释和敏感标记），`dryRun` 只返回新增 / 修改 / 删除的 key；审计记为 `item.replace`
- `deploy/apollo-e2e/run.sh`：用 Docker 起双环境 Apollo 2.4.0、造数据、两种方式导入并逐个比对客户端拿到的配置
- 压测报告 [docs/BENCHMARK.md](docs/BENCHMARK.md)（英文版 `docs/BENCHMARK.en.md`）与可复现的压测工具 `bench/`（`make bench`）：拉取吞吐与延迟、最多 1.5 万个 SSE 长连接的推送延迟 / 内存 / goroutine / 空闲 CPU / GC 停顿、发布吞吐、三副本跨副本推送，以及裸 `net/http` 对照组
- `/metrics` 新增 Go 运行时指标：`go_goroutines`、`go_memstats_heap_inuse_bytes`、`go_memstats_sys_bytes`、`go_gc_cycles_total`、`go_gc_pause_seconds_total`、`go_gc_pause_max_recent_seconds`
- 高可用：存储层支持 MySQL 8 与 PostgreSQL 13+（`-db` / `DBOLLO_DB`），同一个二进制可多副本部署在负载均衡后面；不设置时仍为 SQLite 单机，行为不变
- 跨副本推送：发布、回滚、灰度、公共命名空间和应用设置的变更通过数据库事件表通知其他副本，实测跨副本唤醒约 30 ms（`DBOLLO_EVENT_POLL` 调整轮询间隔）
- 主节点租约：定时发布与数据清理只在一个副本上执行，主节点退出约 2 秒、被强杀 10 秒内由其他副本接管；崩溃时执行到一半的定时发布会被重新执行
- 在线实例列表在副本间共享，副本离线 15 秒后其实例不再计入
- 多个副本同时启动时，建表、迁移、默认管理员和演示数据只执行一次；所有副本主密钥必须一致，不一致的副本拒绝启动
- 数据库暂时不可用时，副本继续用内存中最后读到的配置和鉴权信息回答客户端
- 新参数 `-master-key-file`、`-node-id`、`-advertise`；新接口 `GET /api/cluster`；`/healthz` 返回副本名称；新指标 `dbollo_leader`、`dbollo_cluster_events_received_total`
- 部署示例：`deploy/compose`（PostgreSQL + 3 副本 + Nginx）与 `deploy/kubernetes`（3 副本 Deployment、PDB、Ingress）
- CI 在 MySQL 8.4 与 PostgreSQL 17 上各跑一遍全部 Go 测试，包括集群测试和 3 进程故障切换测试；新增 `make test-mysql`、`make test-postgres`、`make load-cluster`
- Java SDK（`sdk/java`，Java 17+，零第三方依赖）：SSE 实时推送并自动退回长轮询、ETag 兜底校验、本地缓存（与 Go SDK 格式互通）、变更回调、灰度标签、访问令牌
- Spring Boot Starter：作为 `PropertySource` 注入，YAML / JSON 命名空间展开，`@Value` 与 `@ConfigurationProperties` 热更新，`DbolloConfigChangedEvent`；支持 Spring Boot 3 与 4
- CI 增加 Java SDK 测试（Java 17 + Spring Boot 3.5、Java 21 + Spring Boot 4.2，均对真实服务端运行集成测试）
- Python SDK（`sdk/python`，Python 3.10+，零第三方依赖）：同步与 asyncio 客户端，SSE 实时推送并自动退回长轮询、ETag 兜底校验、本地缓存（与 Go / Java SDK 格式互通）、变更回调与异步迭代器、灰度标签、访问令牌、YAML / JSON 展开
- Node.js SDK（`sdk/node`，Node.js 20+，TypeScript，零运行时依赖，ESM + CommonJS）：功能与 Python SDK 一致，回调与 `for await` 两种监听方式，可自定义 `fetch` 走代理
- CI 增加 Python SDK（3.10、3.13）与 Node.js SDK（20、22）测试，均对真实服务端运行集成测试
- 公共命名空间：其他应用关联后直接使用，可按应用覆盖；properties 按 key 合并，JSON / YAML 深度合并，公共 Schema 校验合并结果；公共层发布与灰度会推送到所有关联应用；有关联时禁止删除
- 发布窗口：按应用、按环境配置可发布的星期与时段，支持跨天和时区（`DBOLLO_TZ`）
- 变更冻结：应用级（可选环境）与全局冻结，可提前创建、到期自动失效
- 紧急发布：窗口外或冻结期间由负责人 / 管理员填写原因后发布，版本备注与审计留痕
- 定时发布：发布或审批时指定时间，到点自动发布；线上被他人改过时作废，被冻结或窗口拦下时标记失败并触发 Webhook，执行前可取消
- 控制台：关联公共命名空间、继承项与覆盖、发布管控页面（全局冻结、定时发布列表）、应用设置里的发布窗口与冻结
- 演示数据增加公共命名空间 `common.redis`、发布窗口、冻结和一个定时发布
- Release 工作流（`.github/workflows/release.yml`）：推送到 `main` 时自动打包各平台发行文件并放到运行的 Artifacts；推送 `v*` 标签或在网页上新建 Release 时，先跑测试，再把发行包和 `SHA256SUMS` 挂到对应的 GitHub Release
- Webhook 可靠投递：通知与变更在同一事务写入 `webhook_deliveries` 表，任一副本取出投递，副本崩溃后其他副本在 60 秒租约过期后接管；失败按 1 秒到 30 分钟逐级重试共 7 次；请求头新增 `X-Dbollo-Delivery`（重试不变，用于去重）和 `X-Dbollo-Event`
- 新接口 `GET /api/apps/{app}/webhook-deliveries` 查看投递记录；新指标 `dbollo_webhooks_pending`；新环境变量 `DBOLLO_WEBHOOK_POLL`
- Go SDK 新增 `Options.MaxBackoff`（默认 30 秒）
- 优雅下线：收到 SIGTERM 后 `/healthz` 返回 503、新的 `/v1/watch` 和 `/v1/notifications` 请求返回 503，其他请求继续服务 `-shutdown-delay` / `DBOLLO_SHUTDOWN_DELAY`（默认 0）后再关闭订阅；正在处理的请求做完才退出，不再被取消
- Go SDK 新增 `Options.IdleTimeout`（默认 70 秒，与 Java、Python、Node.js SDK 一致）：事件流静默这么久就重连，避免挂在卡死的副本或半开的连接上
- Kubernetes 清单：Secret 可选 `admin-password` 设置初始管理员密码；设置 `DBOLLO_SHUTDOWN_DELAY=5s`，`terminationGracePeriodSeconds` 调为 20
- `deploy/soak`：边发布边订阅的实测小工具，用于重启、强杀、冻结副本和滚动更新时检查推送与一致性
- 控制台「账号设置」页（侧边栏底部钥匙图标）：查看自己的账号信息，验证当前密码后修改密码，表单即时提示密码规则
- 控制台 Webhook 投递记录：状态、尝试次数、失败原因（HTTP 状态码 + 对方返回内容摘要）、下次重试时间、发出的完整内容，按状态 / 地址 / 事件筛选，分页加载
- 手动重试 Webhook 投递：新接口 `POST /api/apps/{app}/webhook-deliveries/{id}/retry`，仅应用负责人，沿用同一个 `X-Dbollo-Delivery`，写入审计 `webhook.retry`
- `GET /api/apps/{app}/webhook-deliveries` 新增 `status`、`hook`、`event`、`before` 参数，返回 `hookUrl`、`maxAttempts`、`nextAt`、`responseCode`、`error` 和 `payload`

### 文档

- 新增[客户端鉴权指南](docs/CLIENT-AUTH.md)（英文版 `docs/CLIENT-AUTH.en.md`）：三种模式、服务端参数、各 SDK 和 HTTP 的凭据配置、老应用平滑开启的步骤、Apollo 导入、升级说明、接口与指标；README（四种语言）补充默认鉴权、配置参数和上线检查项
- 密钥管理文档 [docs/KEYS.md](docs/KEYS.md)（英文版 `docs/KEYS.en.md`）：配置、轮换、更换主密钥、从 1.1 升级、备份与找回、测试情况；README、设计文档和 SECURITY.md 相应更新
- README 改写为完整的产品文档，提供英文（`README.md`）、简体中文、日语、韩语四个版本
- 新增 `CONTRIBUTING.md`（中英文）、`SECURITY.md`，以及 Issue 与 Pull Request 模板
- 部署实测报告 [docs/DEPLOY-TEST.md](docs/DEPLOY-TEST.md)（英文版 `docs/DEPLOY-TEST.en.md`）：仓库 Dockerfile 构建与运行，Kubernetes 三副本清单在单节点 k3s 上的部署、删 Pod、强杀、副本卡死和滚动更新

### 变更

- **新建应用默认要求客户端携带令牌**（以前默认不要求）。已有应用升级后保持原设置；用 `POST /api/apps` 建应用、随后用不带令牌的客户端读取的脚本，要给客户端配令牌，或传 `"clientAuthMode": "off"`，或把 `-client-auth-default` 设为 `off`。升级与老应用的切换步骤见[客户端鉴权指南 · 升级说明](docs/CLIENT-AUTH.md#升级说明)
- `PUT /api/apps/{app}` 的请求体里既没有 `clientAuthMode` 也没有 `clientAuth` 时保留原来的鉴权模式（以前会被当成关闭）
- 客户端 401 区分“没带令牌”和“令牌无效或不属于该应用 / 环境”，并带 `WWW-Authenticate: Bearer` 头
- MySQL / PostgreSQL 迁移第 3 步：`dbollo_instances` 增加 `anon` 列。多副本滚动升级期间不要把应用改成观察模式，旧版本副本不认识它
- 演示数据：订单服务为观察模式，支付网关和公共配置为强制，商品搜索为关闭
- 压测工具 `bench/` 和部署实测工具 `deploy/soak` 建的应用显式关闭客户端鉴权，数字与之前的报告可比
- **受保护环境真正限制写入**：PRO 等受保护环境里，应用编辑者只能查看，只有负责人和被单独授权为编辑者的成员能改草稿、发布、回滚、灰度、同步写入和取消定时发布。**升级后原来的编辑者改不了 PRO**，需要负责人在“成员与权限”里授权，或由管理员取消该环境的保护。负责人和 Open API 读写令牌不受影响
- **不再有默认密码 admin123**：首次启动没有设置 `DBOLLO_ADMIN_PASSWORD` 时，生成一次性密码打印到日志，首次登录必须修改；只有 `-demo` 仍用 `admin123`。已有部署里 `admin` 仍是 `admin123` 时，下次登录会被要求先改密码，改之前其他接口返回 403 `password_change_required`
- 密码规则新增：拒绝 `admin123`、`12345678`、`password` 等常见密码
- 限定了环境的令牌在搜索、审计日志、审批申请、定时发布、冻结、发布窗口和集群列表里只看得到自己的环境

- 控制台界面用 shadcn/ui + Tailwind CSS 重做：黑白灰的简洁风格，新的侧边栏和顶栏，表格、表单、弹窗、提示统一成 shadcn/ui 组件，支持浅色 / 深色 / 跟随系统（在侧边栏底部的账号菜单或顶栏按钮里切换），手机宽度下侧边栏可收起。所有页面的功能、接口和路由不变。审计日志补上了关联公共命名空间、发布窗口、变更冻结、紧急发布和定时发布这几类操作的中文说明。README 和 docs/screenshots 换成新界面截图
- 客户端拉取的鉴权信息缓存 10 秒，令牌的最近使用时间每分钟最多写一次；同一命名空间的并发缓存加载合并为一次数据库读取
- 全局搜索改为显式不区分大小写匹配（在 MySQL / PostgreSQL 上行为与 SQLite 一致）
- 灰度期间允许全量发布、回滚和批准申请，需指定 `grayStrategy`（`end` 结束灰度 / `keep` 保留灰度）
- 被冻结或发布窗口拦下的写操作返回 HTTP 409，正文带 `gate` 说明原因
- 客户端配置响应新增 `layers` 字段；关联命名空间的 `releaseId` 为两层组合值（小于 2^53），旧 SDK 无需升级
- 修改密码后，该用户在所有副本上的其他控制台登录立即失效，当前浏览器自动换新会话；会话 Cookie 格式随之变化，**升级后所有人需要重新登录一次**
- 密码规则统一为：8 个字符到 72 字节、首尾不能有空格、不能与用户名相同（创建用户和修改密码都适用；长度按字符计，超长时给出明确提示）
- Webhook 失败时记录对方返回内容的前 200 个字，应用设置里的“最近一次投递”只显示状态码
- Webhook 由“发起变更的副本在内存中投递、失败重试 3 次”改为上面的落库投递，语义为至少一次；灰度规则修改和中止灰度的通知现在与变更在同一事务中写入

### 修复

- 同时发布同一个命名空间时不再丢改动：此前发布先读草稿、再开事务写发布记录，另一个副本（或同一副本上的另一个请求）恰好在两步之间发布了更新的草稿时，较早读到的草稿会作为更高版本发布出去，刚发布的改动从线上版本里消失，只留在草稿里。现在发布在拿到写锁之后重新读取草稿、校验并与当前版本比较；对方已经发出了同样内容时返回“没有需要发布的变更”。MySQL、PostgreSQL 多副本和 SQLite 单副本都受影响，均已修复
- 同类的先检查后写入问题一并修复，检查都移到写事务里：两人同时审批同一申请只会发布一次，第二人收到“申请已被其他人处理”；审批时草稿是否被改过在写锁内确认；定时发布到点时在写锁内确认之后没有新的发布，发布和标记完成在同一事务，不会覆盖刚做的手动发布，也不会被两个副本各执行一次；灰度全量时若灰度刚被结束、全量或重新发布则拒绝，不再把旧的灰度内容推给所有人；结束灰度、修改灰度规则只作用于仍在进行的灰度；回滚、放弃草稿读取的是写锁内的当前版本；同一命名空间不会同时开出两个待审批申请或两个定时发布
- Go SDK 连上推送后重置重连等待时间；此前反复断线后等待会一直累加到 30 秒，即使中间已经成功连上过
- 滚动更新时不再丢请求：此前副本收到 SIGTERM 立即取消所有请求，Kubernetes 摘除前发来的请求被拒绝或中断（实测 222 次发布失败 1 次）
- Go SDK 不再一直挂在卡死的副本上：此前副本冻结但连接不断时收不到任何推送，只能等存活探针重启 Pod
- 设置了 `DBOLLO_ADMIN_PASSWORD` 时，启动日志不再提示“设置 DBOLLO_ADMIN_PASSWORD 来选择密码”

## [1.0.0] - 2026-12-18

首个版本。

### 新增

- 应用 / 环境 / 集群 / 命名空间四级模型，支持 properties、JSON、YAML、文本四种格式
- 草稿、发布、版本历史，任意版本回滚与任意两版本对比
- SSE 实时推送与长轮询，ETag 缓存
- JSON Schema 发布前校验
- 按比例、IP / 网段、标签灰度，全量与撤销
- 发布审批（禁止自批、内容变更自动过期）
- 敏感配置 AES-256-GCM 加密、打码与查看审计
- 环境对比与同步、集群回退、全局搜索、审计日志
- 成员角色、访问令牌、HMAC 签名 Webhook、Prometheus 指标
- React 控制台与 Go SDK
- 演示数据、Dockerfile、多平台构建脚本

# 导出导入（逻辑备份）

[English](BACKUP.en.md)

数据库备份能把整套 Dbollo 恢复到某个时间点，但不适合这些情况：

- **误删一个应用**：只想找回这个应用，不想把整库回退、丢掉其他应用这段时间的改动；
- **搬迁到新集群**：换数据库（例如 SQLite 换 PostgreSQL）、换主密钥，或者只搬一部分应用；
- **灾备**：在另一套实例里保留一份能直接导入的配置。

`dbollo export` 按应用、按环境把配置导出成一个 JSON 文件，`dbollo import` 把它导入同一套或另一套 Dbollo。控制台和 Open API 也能做同样的事。数据库备份仍然要做，两者配合使用。

## 导出什么

| 导出 | 不导出 |
| --- | --- |
| 应用的名称、描述、客户端鉴权模式 | 用户、密码、登录会话 |
| 命名空间：格式、描述、Schema、是否需要审批、是否公共、关联关系 | 访问令牌（明文只在创建时显示一次，也不应该离开实例） |
| 每个环境、每个集群、每个命名空间的**当前发布版本**，以及配置项的备注 | 发布历史（只导出最新版本）、灰度发布、发布申请、定时发布 |
| 可选：还没发布的草稿（`--drafts`） | Webhook（带签名密钥）和投递记录 |
| 应用成员和按环境的授权 | 变更冻结（有时效，属于当时的安排） |
| 发布窗口 | 审计日志、数据密钥和主密钥 |
| 敏感配置的 key 和“敏感”标记；值默认**不导出**，加口令后加密导出 | |

## 敏感配置

导出文件要能在主密钥不同的实例之间使用，所以文件里不会出现用本实例数据密钥加密的值。两种做法：

- **默认：不导出值。** 文件里只有敏感配置的 key 和标记。导入时，目标实例已经有这个 key 的，保留目标实例的值；没有的，以空值写入草稿，这个命名空间**不会被发布**，导入结果会列出缺少的 key，补齐后再发布。
- **用口令加密导出。** 提供一个至少 12 个字符的口令（`DBOLLO_EXPORT_PASSPHRASE` 或 `--passphrase-file`）。每个敏感值用 scrypt（N=32768, r=8, p=1）从口令派生的密钥做 AES-256-GCM 加密，附加数据绑定了应用、环境、集群、命名空间和 key，挪到别的位置就解不开。文件里另有一个校验值，口令不对时导入直接拒绝，不会写入任何内容。导入时解开后由目标实例用它自己的数据密钥重新加密。Dbollo 不保存口令，忘了就解不开。导入只接受 Dbollo 导出时用的这组参数（改过参数的文件直接拒绝），而且导入人至少能写入文件里的一个应用时才会开始派生密钥；派生同时最多进行两个。

不提供不加密的明文导出。导出敏感值需要在那个环境有编辑权限，和在控制台“查看”敏感值的要求一样；只读成员和只读令牌只能导出不含敏感值的文件。

文件里的普通配置是明文。请像对待数据库备份一样保管：限制访问权限（命令行写出的文件权限是 0600），不要放进代码仓库或聊天记录。

## 导出

**控制台**：应用设置 →「备份与迁移」，选择环境、是否带草稿、是否加密敏感值，点“导出”下载文件。

**命令行**（通过 Dbollo 的接口导出，权限和控制台一样）：

```bash
export DBOLLO_SERVER=http://dbollo:8080
export DBOLLO_USER=admin DBOLLO_PASSWORD=...           # 或 DBOLLO_TOKEN=应用的 Open API 令牌
export DBOLLO_EXPORT_PASSPHRASE='一段足够长的口令'        # 不设就不导出敏感值

dbollo export -o all.json                              # 你能看到的全部应用、全部环境
dbollo export --app order,pay --env PRO -o pro.json    # 指定应用和环境
dbollo export --app order --drafts -o order.json       # 连未发布的草稿一起
```

**Open API**：`POST /api/export`，请求体 `{"apps": [...], "envs": [...], "drafts": false, "passphrase": ""}`，返回导出文件本身。Open API 令牌只能导出它所属的应用；限定了环境的令牌只能导出那个环境。

每个导出的应用在审计日志里记一条 `app.export`，写明环境、是否带草稿、敏感值是否导出。

## 导入

导入先对照目标实例的现状做一遍计划，再按计划执行。**先预演**：

```bash
dbollo import -f order.json --dry-run            # 只列出会改什么
dbollo import -f order.json                      # 写入草稿
dbollo import -f order.json --publish            # 写入并发布
```

控制台：侧边栏“导入配置”，选择文件和选项，点“预演”看结果，确认后“开始导入”。Open API：`POST /api/import`，请求体 `{"bundle": <导出文件>, "options": {...}}`，返回导入报告；选项和命令行参数一一对应：`dryRun`、`conflict`、`publish`、`passphrase`、`apps`、`envs`、`envMap`、`skipMembers`、`skipPolicies`。

### 冲突怎么处理

目标实例里已经有、但内容和文件不同的东西（某个命名空间的配置、应用名称、命名空间设置、成员角色、发布窗口）算冲突。`--conflict` 决定怎么办：

| 值 | 行为 |
| --- | --- |
| `skip`（默认） | 保留目标实例的内容，只导入新的部分 |
| `overwrite` | 用文件的内容覆盖，包括别人还没发布的草稿 |
| `fail` | 只要有一处冲突或错误，整个导入都不写入 |

不是冲突的情况：目标里还没有（直接新建）、内容已经一样（不变）、目标的草稿已经是文件里的内容但还没发布（继续发布，方便“先导入草稿、检查后再加 `--publish` 运行一次”）。同一个文件导入多次，第二次起不会再改动，也不会产生新的发布版本。

有几样东西即使用 `overwrite` 也不会被改：

- 命名空间的**格式**不能改，格式不同的命名空间报错跳过；
- 目标里**要求审批**的命名空间不会被改成不要求，**公共**命名空间不会被改成私有（会影响关联它的应用）；
- 已有应用的**客户端鉴权模式**保持目标实例的设置；
- 环境的“受保护”设置保持目标实例的设置；
- 成员只增加或改角色，不删除；导入的人自己的角色不变；目标实例里没有的用户跳过。

### 草稿还是发布

默认只写入草稿，客户端拿到的配置不变，检查后在控制台发布。加 `--publish` 时，导入通过和控制台相同的发布接口发布，规则一样不会被绕过：

- 需要审批的命名空间提交**发布申请**，等别人审批；
- 不在发布窗口里、正在变更冻结、有进行中的灰度或已有待审批的申请时，**不发布**，内容留在草稿里，报告里写明原因；导入不提供紧急发布；
- 缺少敏感值的命名空间不发布；源实例里从没发布过、只有草稿的命名空间也只写入草稿；
- 导出时带了草稿的，先把文件里的发布版本发布出去，再把草稿写回去。

### 权限

导入用的就是你自己的身份，每一步都经过和控制台相同的权限检查：

- 新建环境需要管理员；没有对应环境又不是管理员时，那个环境的内容报错跳过；
- 新建应用需要用户账号（Open API 令牌不能新建应用），导入的人成为新应用的负责人；用应用的 Open API 读写令牌导入时只导入配置，不导入成员和发布窗口；
- 已有应用：新建命名空间、集群，改成员和发布窗口需要负责人；写配置需要在那个环境有编辑权限，**受保护环境（如 PRO）里普通编辑者只能读**，要负责人单独授权；
- 不是应用成员的人不能导入到这个应用。

每个导入的应用在审计日志里记一条 `app.import`，写明导出时间、冲突策略、是否发布和各类动作的数量；导入里的每个具体改动（新建应用、替换草稿、发布等）也像在控制台操作一样各自留痕。

### 其他参数

- `--app order,pay`：只导入文件里的这些应用；
- `--env DEV,PRO`：只导入文件里的这些环境；
- `--env-map PRO=PROD`：文件里的环境导入到目标实例的另一个环境；
- `--skip-members`、`--skip-policies`：不导入成员、发布窗口；
- `--report result.json`：把完整报告存成文件；`-v` 也列出没有变化的项。

退出码：`0` 成功（按 `skip` 跳过的冲突也算成功）；`1` 有错误、冲突，或按 `fail` 没有导入；`2` 参数不对。

公共命名空间和关联它的应用要一起导入，或者目标实例里已经有那个公共命名空间。导入时先建公共命名空间、再建关联，配置也是先发布公共命名空间、再发布各应用的覆盖。

## 恢复演练

备份只有恢复过才算数。建议每个季度做一次，换人做，并记录用了多长时间。

**准备**：一套和生产隔离的演练实例（单机 SQLite 就够），一个有管理员权限的账号，最近一次的导出文件和口令（口令和文件分开保管，例如放在密码管理器里）。

1. **定期导出**。在生产实例上用定时任务每天导出一次，带上敏感值，保存到和数据库备份不同的位置：

   ```bash
   # 口令文件由定时任务从密钥管理系统取出；导出敏感值的账号要在各环境有编辑权限
   dbollo export --server https://dbollo.internal --passphrase-file /run/secrets/export-pass \
       -o /backup/dbollo-$(date +%F).json
   ```

2. **起一套空的演练实例**，用新的主密钥：

   ```bash
   DBOLLO_ADMIN_PASSWORD=... dbollo -addr :18080 -data /tmp/drill
   ```

3. **预演**，确认没有错误，敏感值都解开了（报告里没有“缺少敏感值”）：

   ```bash
   dbollo import --server http://127.0.0.1:18080 -f /backup/dbollo-2026-12-23.json \
       --passphrase-file pass.txt --publish --dry-run
   ```

4. **导入并发布**：去掉 `--dry-run` 再运行一次。

5. **核对**。挑几个关键应用，用客户端令牌分别从生产和演练实例拉配置，逐个命名空间对比：

   ```bash
   curl -s -H "Authorization: Bearer $TOKEN" https://dbollo.internal/v1/configs/order/PRO/default/application | jq -S .configurations > prod.json
   curl -s -H "Authorization: Bearer $DRILL_TOKEN" http://127.0.0.1:18080/v1/configs/order/PRO/default/application | jq -S .configurations > drill.json
   diff prod.json drill.json
   ```

   演练实例里令牌要重新创建（令牌不导出）。

6. **记录结果**：导出文件的时间、导入耗时、差异和遇到的问题。演练完删除演练实例的数据目录。

### 真的出事时

- **误删了一个应用**：从最近的导出文件只导入这个应用，`dbollo import -f 文件 --app order --publish`。导出之后、删除之前的改动找不回来，需要从审计日志里核对后手工补上。客户端令牌和 Webhook 要重新创建、重新配置到应用里。
- **搬迁到新集群**：新实例起好后，`--dry-run` 检查，再 `--publish` 导入；用 `--env-map` 处理环境名不同的情况。切换客户端前用上面的方法核对，令牌和 Webhook 在新实例上重建。
- **整套实例不可用**：优先用数据库备份恢复（能保留发布历史、令牌、审计）；数据库备份也不可用时，用导出文件在新实例上恢复配置。

`go test ./cmd/dbollo -run TestBackupRestoreDrill` 用真实进程自动走一遍上面的流程：导出、删除应用、恢复、再迁到另一套实例（设置 `DBOLLO_TEST_DB` 时用 MySQL 或 PostgreSQL），核对客户端拿到的配置完全一致。CI 在三种数据库上都会运行。

## 文件格式

导出文件是 UTF-8 JSON，最外层的 `format` 固定为 `dbollo-export`，`version` 是格式版本（目前是 `1`）。导入时比当前版本新的文件直接拒绝，旧版本的文件会继续支持。

```json
{
  "format": "dbollo-export",
  "version": 1,
  "exportedAt": "2026-12-23T02:00:00Z",
  "exportedBy": "admin",
  "server": "v1.3.0",
  "drafts": false,
  "secrets": {
    "mode": "encrypted",
    "count": 2,
    "kdf": { "name": "scrypt", "n": 32768, "r": 8, "p": 1, "salt": "…" },
    "check": "…"
  },
  "envs": [ { "name": "PRO", "description": "生产环境", "protected": true } ],
  "apps": [ {
    "id": "order", "name": "订单", "description": "", "clientAuthMode": "enforce",
    "members": [ { "username": "alice", "role": "editor", "envRoles": { "PRO": "editor" } } ],
    "namespaces": [ { "name": "application", "format": "properties", "description": "默认命名空间", "requireApproval": false, "public": false } ],
    "envs": [ {
      "name": "PRO",
      "releasePolicy": { "tz": "Asia/Shanghai", "windows": [ { "days": [1,2,3,4,5], "start": "10:00", "end": "18:00" } ] },
      "clusters": [ {
        "name": "default",
        "namespaces": [ {
          "namespace": "application",
          "release": {
            "version": 12, "title": "…", "createdAt": "…",
            "items": [
              { "key": "db.url", "value": "jdbc:mysql://…", "comment": "主库" },
              { "key": "db.password", "secret": true, "enc": "…" }
            ]
          }
        } ]
      } ]
    } ]
  } ]
}
```

- `release` 是当前发布版本；`draft` 只在导出时带了草稿、且草稿和发布版本不同时出现，是草稿的全部配置项；
- 敏感配置项没有 `value`：`enc` 是加密后的值（base64，前 12 字节是随机数），不加密导出时连 `enc` 也没有；
- JSON、YAML、纯文本格式的命名空间只有一个配置项，key 为 `content`，值是整篇内容；
- 没有发布过、也没有草稿的命名空间不会出现在文件里。

## 已知限制

- 导入不是一个大事务：按应用、命名空间逐步写入，中途出错时已经完成的部分会保留，修好后再运行一次即可（重复导入不会产生多余改动）。`--conflict fail` 只在计划阶段拦截，计划之后、执行期间别人同时改动造成的冲突，按执行时的状态处理；
- 只导出最新的发布版本，回滚到更早的版本需要数据库备份；
- 令牌、Webhook 不导出，迁移后需要重建；
- 导出时要读取的数据都放在内存里，单个导出文件建议控制在几十 MB 以内，应用很多时按应用分批导出；导入请求体上限 64 MB。

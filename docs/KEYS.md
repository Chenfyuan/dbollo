# 密钥管理：主密钥轮换、Vault 与云 KMS

[English](KEYS.en.md)

Dbollo 用 AES-256-GCM 加密敏感配置。从 1.2 起采用**信封加密**：配置值用**数据密钥**加密，数据密钥本身再用**主密钥**（密钥加密密钥，KEK）加密后存进数据库。这样：

- 主密钥可以放在 HashiCorp Vault 或 AWS KMS 里，Dbollo 只在启动和轮换时调用它，平时不碰；
- 数据密钥带版本，可以在线轮换，后台把旧数据重新加密，不停服；
- 换主密钥只需重新包装几十字节的数据密钥，不用重写数据；
- 可以再加一把离线的 RSA 恢复密钥，主密钥丢了也能找回数据。

本地主密钥（`DBOLLO_MASTER_KEY`、`-master-key-file`、`data/master.key`）仍然支持，升级后照常运行。

## 目录

- [概念](#概念)
- [配置主密钥](#配置主密钥)
  - [本地主密钥](#本地主密钥默认)
  - [Vault Transit（推荐）](#vault-transit推荐)
  - [Vault KV](#vault-kv)
  - [AWS KMS](#aws-kms)
  - [其他云（GCP、Azure、阿里云等）](#其他云gcpazure阿里云等)
  - [离线恢复密钥](#离线恢复密钥)
- [轮换数据密钥](#轮换数据密钥)
- [更换主密钥](#更换主密钥)
- [从 1.1 升级](#从-11-升级)
- [备份与找回](#备份与找回)
- [多副本下的行为](#多副本下的行为)
- [命令和接口](#命令和接口)
- [测试情况与限制](#测试情况与限制)

## 概念

| 名称 | 是什么 | 放在哪里 |
| --- | --- | --- |
| 数据密钥（DEK） | 32 字节 AES 密钥，直接加密配置值。每把有版本号，同一时间只有一把是**当前**密钥（active），旧的是**已退役**（retired，只解密不加密）或**已销毁**（destroyed） | 数据库表 `dbollo_keys` / `dbollo_key_wraps`，只存包装后的密文 |
| 主密钥（KEK） | 包装数据密钥的密钥：本地密钥、Vault Transit 密钥、Vault KV 里的密钥或 AWS KMS 密钥 | 你的密钥管理系统 |
| 包装（wrap） | 一把数据密钥被某把主密钥加密后的结果。同一把数据密钥可以有多份包装：主密钥一份、恢复密钥一份、迁移期间旧主密钥一份 | `dbollo_key_wraps` |
| 恢复密钥 | RSA-4096 公私钥对。服务端只拿公钥，给每把数据密钥多做一份包装；私钥离线保管 | 公钥给服务端，私钥离线 |

加密值的格式：

```text
enc:v1:<base64>          1.1 及以前的格式，用数据密钥 0（即 1.1 的主密钥）加密
enc:v2:<版本>:<base64>    1.2 的格式，用对应版本的数据密钥加密
```

每把数据密钥旁边存一个校验值（HMAC，不泄露密钥），解开后先比对，主密钥配错会在启动时直接报出来，而不是等到读配置时才出错。

## 配置主密钥

所有副本和 `dbollo keys` 命令都用同一组参数：

| 参数 | 环境变量 | 说明 |
| --- | --- | --- |
| `-kms` | `DBOLLO_KMS` | 主密钥。留空则使用本地主密钥 |
| `-previous-kms` | `DBOLLO_PREVIOUS_KMS` | 逗号分隔的旧主密钥，只用来解开旧的包装（迁移、找回时用） |
| `-recovery-public-key` | `DBOLLO_RECOVERY_PUBLIC_KEY` | 逗号分隔的 RSA 恢复公钥文件（PEM） |
| `-master-key-file` | `DBOLLO_MASTER_KEY_FILE` | 本地主密钥文件 |
| | `DBOLLO_MASTER_KEY` | 本地主密钥（64 位十六进制） |
| | `DBOLLO_KEY_REFRESH` | 副本重新读取密钥表的间隔，默认 `10s` |

`-kms` 和 `-previous-kms` 的写法：

| 写法 | 含义 |
| --- | --- |
| `vault-transit://dbollo?mount=transit` | Vault Transit 密钥 `dbollo`，挂载点默认 `transit` |
| `vault-kv://dbollo/master?mount=secret&field=key` | Vault KV v2 密钥里的一个字段，值是 64 位十六进制；挂载点默认 `secret`，字段默认 `key` |
| `awskms://alias/dbollo?region=ap-southeast-1` | AWS KMS 对称密钥，可写 key ID、ARN 或 `alias/名字`；`endpoint=` 可指定 VPC 终端节点或 LocalStack |
| `file:///etc/dbollo/old.key` | 文件里的本地密钥（只用于 `-previous-kms`） |
| `env://OLD_MASTER_KEY` | 环境变量里的本地密钥（只用于 `-previous-kms`） |
| `rsa-private:///secure/recovery.pem` | 恢复私钥（只用于 `-previous-kms`，找回时用） |

### 本地主密钥（默认）

不设 `-kms` 时和以前一样：单机 SQLite 在数据目录生成 `master.key`；MySQL / PostgreSQL 必须给所有副本同一个 `DBOLLO_MASTER_KEY` 或 `-master-key-file`。区别是这把密钥现在只包装数据密钥，数据密钥可以轮换。

### Vault Transit（推荐）

主密钥不出 Vault，Dbollo 只调用加密、解密接口。

```bash
vault secrets enable transit
vault write -f transit/keys/dbollo
vault write transit/keys/dbollo/config deletion_allowed=false   # 默认就是 false，确认一下
```

最小权限策略：

```hcl
path "transit/encrypt/dbollo" { capabilities = ["update"] }
path "transit/decrypt/dbollo" { capabilities = ["update"] }
path "transit/rewrap/dbollo"  { capabilities = ["update"] }   # dbollo keys rewrap 需要
path "transit/keys/dbollo"    { capabilities = ["read"] }     # 可选：启动时检查密钥存在
```

启动参数：

```bash
export VAULT_ADDR=https://vault.internal:8200
export DBOLLO_KMS=vault-transit://dbollo
# 任选一种登录方式
export VAULT_TOKEN=...                           # 令牌
export VAULT_TOKEN_FILE=/vault/token             # 令牌文件（如 Vault Agent 写出的），被拒绝时会重新读取
export VAULT_ROLE_ID=... VAULT_SECRET_ID=...     # AppRole（或 VAULT_SECRET_ID_FILE），挂载点 VAULT_APPROLE_MOUNT，默认 approle
export VAULT_K8S_ROLE=dbollo                     # Kubernetes 认证，用 Pod 的 ServiceAccount 令牌，挂载点 VAULT_K8S_MOUNT，默认 kubernetes
# 可选：VAULT_NAMESPACE（企业版 / HCP）、VAULT_CACERT（自签证书）
```

令牌过期或被吊销时（Vault 返回 403），Dbollo 会用令牌文件、AppRole 或 Kubernetes 认证重新登录一次再重试。

在 Vault 里轮换 Transit 密钥（`vault write -f transit/keys/dbollo/rotate`）对 Dbollo 透明：旧包装照样能解开。之后可以运行 `dbollo keys rewrap`，让 Vault 把包装更新到最新版本，再按需调高 `min_decryption_version`。

### Vault KV

适合还没开 Transit 的团队：在 KV v2 里存一把 64 位十六进制的密钥，Dbollo 启动时读出来，在本地做包装。

```bash
vault kv put secret/dbollo/master key=$(openssl rand -hex 32)
export DBOLLO_KMS='vault-kv://dbollo/master?mount=secret&field=key'
```

策略需要 `read` 权限：`path "secret/data/dbollo/master" { capabilities = ["read"] }`。

包装记录了 KV 版本号。往同一个路径写入新版本就是换主密钥：重启副本或运行 `dbollo keys rewrap` 会用新版本重新包装，旧版本仍可读出来解开旧包装；确认无误后 `dbollo keys prune-wraps -yes` 删除旧包装。不要用 `vault kv destroy` 销毁还有包装在用的版本。

和 Transit 相比，KV 方式会把主密钥读进 Dbollo 进程内存。能用 Transit 就用 Transit。

### AWS KMS

```bash
aws kms create-key --description dbollo --key-usage ENCRYPT_DECRYPT
aws kms create-alias --alias-name alias/dbollo --target-key-id <KeyId>
aws kms enable-key-rotation --key-id <KeyId>      # 可选：KMS 自动轮换，对 Dbollo 透明
export DBOLLO_KMS='awskms://alias/dbollo?region=ap-southeast-1'
```

凭证走 AWS SDK 默认链：环境变量、`~/.aws`、EKS 的 IRSA / Pod Identity、ECS 任务角色、EC2 实例角色。所需权限：

```json
{
  "Effect": "Allow",
  "Action": ["kms:Encrypt", "kms:Decrypt", "kms:DescribeKey"],
  "Resource": "arn:aws:kms:ap-southeast-1:111122223333:key/<KeyId>",
  "Condition": { "StringLike": { "kms:EncryptionContext:dbollo-dek": "dbollo-dek:v*" } }
}
```

每次包装都带加密上下文 `{"dbollo-dek": "dbollo-dek:v<版本>"}`，会出现在 CloudTrail 里，也可以像上面那样在策略里强制要求。私有网络里可以用 `endpoint=https://vpce-...kms.ap-southeast-1.vpce.amazonaws.com` 指向 VPC 终端节点。

> ⚠️ AWS KMS 只在 LocalStack 上实测过，没有在真实 AWS 账号上测试，见[测试情况](#测试情况与限制)。

### 其他云（GCP、Azure、阿里云等）

暂不直接支持 GCP Cloud KMS、Azure Key Vault 和阿里云 KMS。可以：

1. **经过 Vault**：Vault 自己的封存密钥可以托管在这些云的 KMS 上（auto-unseal），Dbollo 用 Vault Transit；
2. **用密钥文件**：用各云的 Secret Manager 加 Kubernetes Secrets Store CSI Driver（或 External Secrets Operator）把一把 64 位十六进制密钥挂载成文件，配 `-master-key-file`。这和 Vault KV 一样，主密钥会进入进程内存。

需要直接对接哪一家，欢迎提 Issue。

### 离线恢复密钥

建议任何部署都配一把。主密钥（不管是本地、Vault 还是 KMS）丢失、被误删或权限被收回时，可以用它找回全部数据。

```bash
dbollo keys gen-recovery-key -out recovery.pem -pub recovery.pub.pem
# recovery.pem：私钥，能解开所有敏感配置，离线保存（保险柜、密码管理器、硬件令牌），不要放到服务器上
# recovery.pub.pem：公钥，发给所有副本
export DBOLLO_RECOVERY_PUBLIC_KEY=/etc/dbollo/recovery.pub.pem
```

配好后，副本启动时会给每把数据密钥补一份恢复包装，以后轮换出的新数据密钥也会自动带上。`dbollo keys status` 里如果某把数据密钥只有一份包装且没配恢复密钥，会给出警告。

## 轮换数据密钥

什么时候需要：定期轮换（比如每年），或者怀疑数据库备份和主密钥同时泄露。

```bash
dbollo keys rotate            # 或者管理员调用 POST /api/admin/keys/rotate
dbollo keys status -count     # 看进度和每把密钥还加密着多少个值
```

过程：

1. 生成新数据密钥，用主密钥和恢复密钥包装，设为当前密钥；原来的当前密钥变成已退役，仍能解密。
2. 所有副本在 `DBOLLO_KEY_REFRESH`（默认 10 秒）内读到新密钥，之后新写入的敏感配置都用新密钥。某个副本遇到不认识的版本时也会立刻重读一次。
3. 等待宽限期（`2 × DBOLLO_KEY_REFRESH + 5s`，默认 25 秒），确保没有副本还在用旧密钥加密。
4. 主节点在后台分批重新加密：草稿配置项、全部历史发布、发布申请快照、定时发布快照。每批 200 行，进度存在 `dbollo_key_jobs` 表里，进程重启或主节点切换后从断点继续。每行按“读到的旧值还在才更新”的方式写回，不会覆盖并发修改。最后统计一遍，如果还有旧版本的值（比如宽限期内慢一步的副本写入的），会再扫一轮。
5. 完成后，`status` 里旧密钥的计数为 0，可以销毁：

```bash
dbollo keys destroy -version 0 -yes
```

销毁会再全量检查一遍，还有值用这把密钥就拒绝；当前密钥、刚退役不到宽限期的密钥也拒绝。销毁后删掉它的所有包装，副本会丢掉内存中的旧密钥并清空本地配置缓存。

注意：

- 不想等服务端，也可以在任意一台机器上运行 `dbollo keys rotate -wait` 或 `dbollo keys reencrypt`，在前台完成重新加密。和服务端同时跑也安全，同一时间只有一个执行者（租约）。
- 发布记录的 `checksum` 不变：它标识的是发布内容，重新加密不改变明文，客户端不会因此重新拉取。
- 控制台登录会话用当前数据密钥签名，轮换后旧会话仍然有效，直到旧密钥被销毁，那之后需要重新登录。
- 数据量很大时重新加密需要一些时间（每批之间默认停 20 毫秒），期间一切照常服务。

## 更换主密钥

比如从本地主密钥搬到 Vault，或从 Vault 搬到 AWS KMS。只重新包装数据密钥，不重写数据。

1. 新主密钥设为 `-kms`，旧的放进 `-previous-kms`（本地主密钥继续用 `DBOLLO_MASTER_KEY` / `-master-key-file` 也行），先运行一次：

   ```bash
   DBOLLO_KMS=vault-transit://dbollo DBOLLO_MASTER_KEY=<旧密钥> dbollo keys rewrap
   ```

   或者直接用这组参数滚动重启副本，副本启动时会自动补上新包装。
2. 所有副本都换成新参数并确认正常后，删除旧包装：

   ```bash
   DBOLLO_KMS=vault-transit://dbollo dbollo keys prune-wraps -yes
   ```

3. 去掉旧密钥的配置，再重启一次。

`prune-wraps` 只删除既不是当前主密钥、也不是恢复密钥的包装，并且只在这把数据密钥已经有当前主密钥包装时才删，不会把数据密钥删到解不开。

> 如果担心旧主密钥已经泄露：攻击者拿着旧主密钥和数据库备份能解开当时的数据密钥。这时除了换主密钥，还要[轮换数据密钥](#轮换数据密钥)并销毁旧的。

## 从 1.1 升级

升级不需要停服，也不需要重写数据：

1. 用 1.2 替换二进制，参数不变（继续用原来的本地主密钥）。第一个启动的 1.2 副本会把 1.1 的主密钥导入为**数据密钥 0**，并用主密钥包装。它会先用这把密钥解开一个现有的敏感配置（多副本时还比对密钥指纹），对不上就拒绝启动，不会写入任何东西。
2. 只要还没轮换，数据密钥 0 一直是当前密钥，写入格式仍是 `enc:v1:`，1.1 和 1.2 副本可以混跑，回退到 1.1 也没问题（新增的三张表 1.1 不会读）。
3. 想升级的同时改用 Vault 或 KMS：设 `-kms`，同时**保留**原来的 `DBOLLO_MASTER_KEY`（或 `-master-key-file`、`data/master.key`）至少启动一次，让它导入数据密钥 0（这时数据密钥 0 只由 Vault / KMS 包装）。之后就可以去掉旧的本地密钥配置。注意旧密钥本身就是数据密钥 0，已有的值仍是用它加密的；要让它彻底作废，再[轮换数据密钥](#轮换数据密钥)并销毁数据密钥 0。
4. **全部副本都升级到 1.2 之后**再做第一次轮换。轮换后数据库里会出现 `enc:v2:` 的值，1.1 读不了；所以轮换时会把集群的密钥指纹改为 `keyring`，此后 1.1 副本启动会报“master key does not match”并拒绝启动，而不是读到一半出错。轮换后不能再回退到 1.1。

## 备份与找回

一定要分开保存的三样东西：

| 东西 | 丢了会怎样 | 建议 |
| --- | --- | --- |
| 数据库备份 | 配置本身丢了 | 照常备份；它只含包装后的数据密钥，单独泄露不会暴露敏感配置 |
| 主密钥 | 无法解开数据密钥 | 本地密钥：和数据库备份分开存，比如密码管理器。Vault：备份 Vault（Raft 快照），Transit 密钥保持 `deletion_allowed=false`，必要时开启 `exportable` 并做加密备份。AWS KMS：用密钥策略禁止 `kms:ScheduleKeyDeletion`，删除等待期设为最长 30 天，跨区域可用多区域密钥 |
| 恢复私钥 | 主密钥丢失时就没有后路 | 离线保存，最好两处；它能解开所有敏感配置，按最高级别保管 |

**用恢复私钥找回**（主密钥丢了，或 Vault / KMS 不可用）：

```bash
# 1. 准备一把新的主密钥（本地、Vault 或 KMS 均可），连同恢复私钥一起运行 rewrap
DBOLLO_MASTER_KEY=$(openssl rand -hex 32) \
DBOLLO_PREVIOUS_KMS=rsa-private:///secure/recovery.pem \
  dbollo keys rewrap
# 2. 副本改用新主密钥启动；确认正常后删除已经无用的旧包装
dbollo keys prune-wraps -yes
# 3. 把恢复私钥收回离线保管。如果它在过程中暴露过，生成一对新的恢复密钥，并轮换数据密钥
```

**例行检查**：`dbollo keys status` 没有警告；每季度在一台隔离机器上用数据库备份和恢复私钥演练一次找回。

## 多副本下的行为

- 密钥都在共享数据库里，所有副本必须能解开当前所有数据密钥，否则拒绝启动，并在错误里列出数据密钥有哪些包装、本机配置了哪些主密钥。
- 每个副本每 `DBOLLO_KEY_REFRESH` 重读一次密钥表；读到新密钥、密钥被销毁时清空本机的配置缓存。
- 重新加密只在主节点上跑，靠 `dbollo_key_jobs` 里的租约保证同一时间只有一个执行者；主节点切换后由新主节点接着做。
- 轮换和重新加密都不阻塞读写，客户端拉取不受影响。实测：三副本 PostgreSQL 集群在一边持续改写敏感配置、一边客户端不停拉取的情况下轮换，约 10 秒完成，拉取和写入零错误（见下文）。

## 命令和接口

```text
dbollo keys status [-count] [-json]     数据密钥、包装、重新加密进度；-count 统计每把密钥加密的值数
dbollo keys rotate [-wait]              生成新数据密钥；-wait 在前台重新加密并等待完成
dbollo keys reencrypt                   在前台执行或继续未完成的重新加密
dbollo keys rewrap                      用当前 -kms 和恢复密钥补齐包装；Transit 主密钥还会更新到最新版本
dbollo keys prune-wraps -yes            删除不再配置的主密钥的包装
dbollo keys destroy -version N -yes     销毁已退役且不再使用的数据密钥
dbollo keys gen-recovery-key -out recovery.pem -pub recovery.pub.pem
```

这些命令和服务端用同一组 `-db`、`-data`、`-kms` 等参数（或 `DBOLLO_*` 环境变量），可以在服务运行时执行。

管理员接口：

- `GET /api/admin/keys`：同 `status`，加 `?count=1` 统计
- `POST /api/admin/keys/rotate`：开始轮换，后台重新加密；审计记为 `key.rotate`

## 测试情况与限制

已验证：

- 单元和集成测试在 SQLite、MySQL 8.4、PostgreSQL 17 上都跑过（`go test ./...`）：新库、从 1.1 数据库导入、轮换、中断后续跑、两个副本之间发现新密钥、并发执行者互斥、销毁的各种拒绝条件、换主密钥、恢复密钥找回、管理接口。
- `internal/kms` 用真实 Vault 1.18（开发模式）测过 Transit 和 KV，用 LocalStack 4.14 测过 AWS KMS（含加密上下文校验）；CI 新增的 `keys` 任务每次都起这两个服务跑一遍，此外还有一个模拟 Vault 覆盖令牌文件重新登录、KV 多版本等情况。
- `scripts/keys-e2e.py` 用真实进程完整走了一遍：1.1 二进制在 PostgreSQL 上写入敏感配置（草稿、发布、发布申请、定时发布）→ 1.1 与 1.2 副本混跑升级并改用 Vault Transit（仅有加解密权限的令牌）→ 三副本在持续写入和拉取下在线轮换（重新加密 49 个值，约 1000 次拉取零错误），1.1 副本此后拒绝启动 → 销毁数据密钥 0 → 从 Vault 迁到 AWS KMS（LocalStack）→ 假设 KMS 密钥丢失，用恢复私钥找回到新的本地主密钥。

没有测过的：

- **真实 AWS 账号**上的 KMS（IAM 角色、IRSA、VPC 终端节点、跨区域）。LocalStack 的 KMS 行为和真实服务基本一致，但权限和网络只有真实环境才能验证。
- Vault 的 AppRole、Kubernetes 认证、命名空间和 TLS 只有代码和模拟测试，没有在真实 Vault 上跑过；实测只用了令牌登录。
- 大数据量（几十万条历史发布）下重新加密的耗时。

不在本次范围内的：

- Webhook 签名密钥目前明文存储（服务端要用它计算签名），不受数据密钥保护。
- 密文的附加数据只有密钥版本，没有绑定应用、环境和 key。1.4.0 起服务端只解密标为敏感的项，用户输入的 `enc:` 开头的文字也照样重新加密，所以拿着数据库备份里的密文去控制台粘贴、再读回明文已经不行；但能直接**改写**数据库的人仍然可以把一个密文挪到另一个敏感项上。把位置写进附加数据要重新加密全部旧值，计划随后做。
- 已经发给客户端、写在客户端本地缓存里的配置不受影响，轮换只改变服务端存储。

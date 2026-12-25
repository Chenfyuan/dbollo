# 单点登录（OIDC / OAuth2、CAS、LDAP）

[English](SSO.en.md) | 中文

Dbollo 可以接入公司已有的身份系统，让大家用公司账号登录控制台：

| 类型 | 适用场景 | 登录方式 |
| --- | --- | --- |
| `oidc` | Keycloak、Okta、Azure AD / Entra ID、Authing、各类 IDaaS，以及支持 OpenID Connect 的自建 SSO | 跳转到身份系统登录 |
| `oauth2` | 只有 OAuth 2.0 授权码 + 用户信息接口、没有 OIDC 的老系统 | 跳转到身份系统登录 |
| `cas` | Apereo CAS 及兼容 CAS 2.0 / 3.0 协议的单点登录（国内很多企业、高校在用） | 跳转到 CAS 登录 |
| `ldap` | OpenLDAP、Active Directory | 在 Dbollo 登录页输入域账号密码 |

可以同时配置多个，登录页会把它们都列出来。原有的 Dbollo 账号密码登录保留，可以只留给管理员作为应急入口。

所有和公司相关的信息（地址、Client ID、密钥、绑定账号、过滤器）都写在一个 YAML 配置文件里，由部署的人自己填，不在代码和镜像里。

## 目录

- [快速开始](#快速开始)
- [配置文件](#配置文件)
- [OIDC](#oidc)
- [OAuth 2.0](#oauth-20)
- [CAS](#cas)
- [LDAP / Active Directory](#ldap--active-directory)
- [账号与权限映射](#账号与权限映射)
- [密码登录与应急入口](#密码登录与应急入口)
- [退出登录](#退出登录)
- [多副本与反向代理](#多副本与反向代理)
- [安全设计](#安全设计)
- [排错](#排错)
- [本地试用与测试](#本地试用与测试)
- [已知限制](#已知限制)

## 快速开始

1. 在身份系统里为 Dbollo 注册一个应用，回调地址填 `https://<Dbollo 地址>/api/auth/<id>/callback`（`<id>` 是下面配置里的 `id`）。
2. 写配置文件 `auth.yaml`：

   ```yaml
   publicUrl: https://dbollo.example.com
   passwordLogin: admins          # 只有管理员还能用 Dbollo 密码登录
   providers:
     - id: corp
       type: oidc
       name: 公司账号
       issuer: https://sso.example.com/realms/main
       clientId: dbollo
       clientSecret: ${DBOLLO_OIDC_SECRET}
       groupsAttribute: groups
       adminGroups: [dbollo-admins]
   ```

3. 启动时指定配置文件，密钥用环境变量传入：

   ```bash
   DBOLLO_OIDC_SECRET='...' dbollo -auth-config /etc/dbollo/auth.yaml
   # 或 DBOLLO_AUTH_CONFIG=/etc/dbollo/auth.yaml
   ```

   启动日志会列出加载的登录方式：

   ```
   single sign-on: corp (oidc, 公司账号)
   single sign-on: password login for admins
   ```

4. 打开控制台，登录页会出现“使用 公司账号 登录”按钮。第一次登录时自动创建账号。

## 配置文件

用 `-auth-config` 参数或 `DBOLLO_AUTH_CONFIG` 环境变量指定。不指定时没有单点登录，行为和以前一样。

**环境变量**：任何值都可以写成 `${变量名}`，启动时替换成环境变量的值。变量没有设置时启动失败，这样漏配的密钥在启动时就能发现，而不是等到第一个人登录。替换发生在 YAML 解析之后，所以密钥里含引号、`#`、`: ` 也不会破坏文件结构。

**拼写检查**：未知的字段（比如把 `clientId` 写成 `clientID`）会报错并拒绝启动。

### 顶层字段

| 字段 | 默认值 | 说明 |
| --- | --- | --- |
| `publicUrl` | 配了 OIDC、OAuth2 或 CAS 时必填 | 用户访问控制台的地址，如 `https://dbollo.example.com`。回调地址、CAS 的 service 和退出后的返回地址都由它拼出，从不取请求里的 `Host` 或 `X-Forwarded-Host`（这两个头客户端可以伪造，曾被用来接管 CAS 账号）。配了这几种登录方式却没填时，Dbollo 拒绝启动；只配 LDAP 时可以不填 |
| `passwordLogin` | `all` | 谁还能用 Dbollo 自己的账号密码登录：`all` 所有人；`admins` 只有管理员（推荐，作为应急入口）；`off` 完全关闭（必须至少配置一个登录方式） |
| `providers` | 无 | 登录方式列表 |

### 每个登录方式通用的字段

| 字段 | 默认值 | 说明 |
| --- | --- | --- |
| `id` | 必填 | 小写字母、数字、`_`、`-`，最长 32 个字符。出现在回调地址里，**上线后不要改**（账号上记录的来源就是它） |
| `type` | 必填 | `oidc`、`oauth2`、`cas` 或 `ldap` |
| `name` | 同 `id` | 登录页上显示的名字，如“公司账号”“域账号” |
| `usernameAttribute` | 见各类型 | 用哪个声明 / 属性作为 Dbollo 用户名 |
| `displayAttribute` | 见各类型 | 用哪个声明 / 属性作为显示名 |
| `groupsAttribute` | 无 | 用哪个声明 / 属性读取用户所在的组、角色或部门，用于权限映射 |
| `keepUsernameCase` | `false` | 默认把用户名转成小写，`Alice` 和 `alice` 是同一个账号；设为 `true` 保留原样 |
| `autoCreate` | `true` | 第一次登录时自动创建账号。设为 `false` 时，需要管理员先在“用户与环境”里建好同名账号（见下文） |
| `linkLocalUsers` | `false` | 允许单点登录接管同名的 Dbollo 本地账号，见[同名账号](#同名的本地账号) |
| `linkProviders` | 无 | 允许这个登录方式使用另外几个登录方式（写它们的 `id`）建的同名账号，见[多个登录方式的同名账号](#多个登录方式的同名账号) |
| `shortGroupNames` | `false` | 组是 DN 或路径时，也按短名匹配（`cn` 的值或路径最后一段），见[组名](#应用角色)。只在只有管理员能建组的身份系统上打开 |
| `allowUnverifiedEmail` | `false` | OIDC 用 `email` 作用户名时，身份系统没确认邮箱（`email_verified` 不是 `true`）也允许登录 |
| `allowedGroups` | 无 | 设置后，只有这些组的成员可以登录 |
| `adminGroups` | 无 | 这些组的成员是 Dbollo 管理员 |
| `roles` | 无 | 组到应用角色的映射 |
| `defaultRoles` | 无 | 每个通过这个方式登录的人都获得的应用角色 |

嵌套的声明用点号表示，如 Keycloak 的 `realm_access.roles`；名字本身带点号的声明（如 `https://example.com/groups`）也能直接写。

用户名只能包含字母、数字和 `_ . @ -`，最长 64 个字符，所以邮箱可以直接当用户名。

## OIDC

```yaml
- id: corp
  type: oidc
  name: 公司账号
  issuer: https://sso.example.com/realms/main
  clientId: dbollo
  clientSecret: ${DBOLLO_OIDC_SECRET}
  scopes: [openid, profile, email, groups]   # 默认 openid profile email
  usernameAttribute: preferred_username     # 默认值；也可以用 email、sub 或工号声明，见下文
  displayAttribute: name                    # 默认值
  groupsAttribute: groups
```

| 字段 | 说明 |
| --- | --- |
| `issuer` | 必填。Dbollo 读取 `{issuer}/.well-known/openid-configuration` 获得授权、令牌、用户信息、退出和签名密钥的地址 |
| `clientId` / `clientSecret` | 必填 / 选填。公开客户端可以不填 secret，Dbollo 始终使用 PKCE |
| `redirectUrl` | 默认 `{publicUrl}/api/auth/{id}/callback` |
| `scopes` | 默认 `openid profile email`。有的身份系统要额外的 scope 才返回组，如 `groups` |
| `authUrl` / `tokenUrl` / `userInfoUrl` / `logoutUrl` | 一般不用填，用于覆盖发现文档里的地址 |
| `authStyle` | Client Secret 放在哪里：`auto`（默认，自动尝试）、`header`（HTTP Basic）、`params`（表单字段） |

**流程**：授权码模式 + PKCE（S256）+ `state` + `nonce`。Dbollo 用身份系统公布的密钥校验 ID Token 的签名、颁发者、受众、有效期和 nonce。很多身份系统默认不把组放进 ID Token，这时 Dbollo 会再请求一次用户信息接口来补齐（并确认两边的 `sub` 一致）。

**用户名用哪个声明**：用户名决定登进哪个 Dbollo 账号，要选用户自己改不了的声明。

- `preferred_username`（默认）：OIDC 规范第 5.7 节写明它不保证唯一、也不保证不变，有的身份系统允许用户自己改。Keycloak 默认不允许改（领域设置里 “Edit username” 关闭时），Azure AD 里它是 UPN，由管理员维护。确认你的身份系统不让用户改它再用；
- `email`：Dbollo 要求身份系统确认过这个邮箱，即 ID Token 或用户信息里 `email_verified` 为 `true`，否则拒绝登录，因为很多身份系统允许用户随便填邮箱，包括同事的。身份系统不发这个声明、又确认邮箱由管理员维护时，可以设 `allowUnverifiedEmail: true`；
- `sub` 或工号类声明：最稳妥，但用户名会是一串 ID。

Dbollo 拒绝没有 `sub` 的 ID Token，也拒绝没有 `sub` 或 `sub` 和 ID Token 不一致的用户信息响应。

**在身份系统里要配置的**：

- 回调地址（Redirect URI）：`https://dbollo.example.com/api/auth/corp/callback`
- 退出后返回地址（Post logout redirect URI）：`https://dbollo.example.com/login`
- 让 ID Token 或用户信息里带上组：Keycloak 在客户端的 Mappers 里加 “Group Membership”（关掉 Full group path），Azure AD 在“令牌配置”里加组声明，Okta 在授权服务器里加 `groups` 声明

**Keycloak 用角色代替组**：`groupsAttribute: realm_access.roles`（领域角色）或 `resource_access.dbollo.roles`（客户端角色）。

**Azure AD / Entra ID**：`issuer: https://login.microsoftonline.com/<租户 ID>/v2.0`，用户名一般用 `usernameAttribute: preferred_username`（即 UPN），组声明默认是组的对象 ID，在 `roles` 里写 ID 即可。

## OAuth 2.0

适用于没有 OIDC、只提供授权码和用户信息接口的系统（比如一些自研 SSO、Gitea 等）。

```yaml
- id: legacy
  type: oauth2
  name: 统一认证
  clientId: dbollo
  clientSecret: ${DBOLLO_OAUTH_SECRET}
  authUrl: https://sso.example.com/oauth2/authorize
  tokenUrl: https://sso.example.com/oauth2/token
  userInfoUrl: https://sso.example.com/oauth2/userinfo
  scopes: [user]
  usernameAttribute: username        # 默认 username
  displayAttribute: name             # 默认 name
  groupsAttribute: data.departments  # 嵌套字段用点号
  logoutUrl: https://sso.example.com/logout   # 选填，退出时跳转
```

`authUrl`、`tokenUrl`、`userInfoUrl` 必填。用户信息接口必须返回 JSON 对象，Dbollo 带 `Authorization: Bearer <access_token>` 请求它。同样使用 PKCE 和 `state`。

## CAS

```yaml
- id: cas
  type: cas
  name: 统一身份认证
  serverUrl: https://cas.example.com/cas
  casVersion: 3                # 默认 3（/p3/serviceValidate，返回属性）；老服务器用 2
  usernameAttribute: ""        # 默认用 <cas:user>；也可以用某个属性，如 employeeNumber
  displayAttribute: cn         # 默认 cn
  groupsAttribute: memberOf
```

| 字段 | 说明 |
| --- | --- |
| `serverUrl` | 必填，CAS 的根地址（`/login`、`/logout`、`/p3/serviceValidate` 都在它下面） |
| `serviceUrl` | 默认 `{publicUrl}/api/auth/{id}/callback` |
| `casVersion` | `3`（默认）或 `2`。CAS 2 的 `/serviceValidate` 一般不返回属性，用不了组映射 |

**在 CAS 里要配置的**：注册 Dbollo 这个服务，`serviceId` 要能匹配回调地址（Dbollo 会在后面加 `?state=...`）和退出后的返回地址，例如 `^https://dbollo\.example\.com/(api/auth/.*|login)$`；属性释放策略里放行显示名和组属性（如 `cn`、`memberOf`）。

属性值是 LDAP DN 时（如 `cn=pay-team,ou=groups,dc=example,dc=com`），在权限映射里既可以写完整 DN，也可以只写 `pay-team`。

## LDAP / Active Directory

LDAP 不跳转，用户在 Dbollo 登录页选择这个方式，输入域账号和密码。

```yaml
- id: ad
  type: ldap
  name: 域账号
  url: ldaps://ad.example.com:636        # 或 ldap://...:389，配合 startTLS
  bindDN: CN=svc-dbollo,OU=Service,DC=example,DC=com
  bindPassword: ${DBOLLO_LDAP_BIND_PASSWORD}
  baseDN: OU=Staff,DC=example,DC=com
  userFilter: (&(objectClass=user)(sAMAccountName={username}))
  usernameAttribute: sAMAccountName
  displayAttribute: displayName
  groupsAttribute: memberOf              # AD 用户条目上直接有所属组
  # memberOf 是组的完整 DN，规则里也写完整 DN
  allowedGroups: ["CN=Dbollo-Users,OU=Groups,DC=example,DC=com"]
  adminGroups: ["CN=Dbollo-Admins,OU=Groups,DC=example,DC=com"]
```

OpenLDAP 一般这样写（按组条目搜索成员）：

```yaml
- id: ldap
  type: ldap
  name: LDAP
  url: ldap://ldap.example.com:389
  startTLS: true
  bindDN: cn=dbollo,dc=example,dc=org
  bindPassword: ${DBOLLO_LDAP_BIND_PASSWORD}
  baseDN: ou=people,dc=example,dc=org
  userFilter: (uid={username})                 # 默认值
  groupBaseDN: ou=groups,dc=example,dc=org
  groupFilter: (|(member={dn})(uniqueMember={dn})(memberUid={username}))   # 默认值
  groupNameAttribute: cn                       # 默认值
```

| 字段 | 默认值 | 说明 |
| --- | --- | --- |
| `url` | 必填 | `ldap://主机:389` 或 `ldaps://主机:636` |
| `startTLS` | `false` | 对 `ldap://` 升级为 TLS |
| `caFile` | 系统根证书 | 自签名或内部 CA 时，指定 PEM 证书文件 |
| `insecureSkipVerify` | `false` | 不校验服务器证书，只用于测试 |
| `bindDN` / `bindPassword` | 匿名 | 查找用户和组用的服务账号，两个一起填。服务账号只需要只读权限 |
| `baseDN` | 必填 | 在哪里查找用户 |
| `userFilter` | `(uid={username})` | 必须包含 `{username}`。AD 用 `(sAMAccountName={username})` 或 `(userPrincipalName={username})` |
| `groupBaseDN` | 无 | 设置后在这里搜索用户所在的组 |
| `groupFilter` | 见上 | 可用 `{dn}`（用户 DN）和 `{username}` |
| `groupNameAttribute` | `cn` | 组名取哪个属性 |
| `timeout` | `10s` | 连接和查询超时 |

**流程**：用服务账号绑定 → 按 `userFilter` 查找用户（必须恰好一条）→ 用用户 DN 和输入的密码绑定验证 → 用服务账号查组。输入的用户名会按 LDAP 规则转义，不能注入过滤器；空密码直接拒绝（很多服务器会把空密码当成匿名绑定而“成功”）。

用户名错误和密码错误返回同样的提示，不暴露账号是否存在。服务账号密码错误、连不上服务器等配置问题会在登录页显示具体原因，并写进服务端日志。

## 账号与权限映射

### 自动建号

第一次登录时，Dbollo 用身份系统给的用户名和显示名创建账号，账号上记录来源（登录方式的 `id`，同一个人用另一个登录方式登录时更新为最近一次的）。这类账号：

- 没有 Dbollo 密码，不能用密码登录，“账号设置”里不显示改密码；
- 在“用户与环境”里带有“单点登录 · id”标记；
- 每次登录时同步显示名。

`autoCreate: false` 时，没有账号的人登录会看到“账号还没有在 Dbollo 开通，请联系管理员”。管理员在控制台建好同名账号后，需要同时开启 `linkLocalUsers: true` 才能让单点登录使用它（见下一节）。

### 同名的本地账号

如果身份系统里的用户名和一个已有的 Dbollo 本地账号（用密码登录的账号）同名，默认**拒绝登录**，提示“用户名已被 Dbollo 本地账号占用”。否则身份系统里任何一个叫 `admin` 的人，都会直接变成 Dbollo 的 admin。

确认两边是同一个人时（比如从密码登录迁移到单点登录），可以设 `linkLocalUsers: true`，让单点登录直接使用这个本地账号。合并后：

- 本地账号的密码仍然可用；
- 本地账号的管理员身份**不会**被 `adminGroups` 改动（避免把应急管理员降级）；
- 应用角色照常按组同步。

### 多个登录方式的同名账号

配置了多个登录方式时，一个单点登录账号只接受建它的那个登录方式（用户列表里显示的“单点登录 · id”）。另一个登录方式里出现同名用户时，默认**拒绝登录**，提示“账号属于身份源 xxx，不能用 yyy 登录”。同一个用户名在两个身份系统里不一定是同一个人：在可以自助注册、可以自己改昵称的 OAuth2 站点里，任何人都能把名字改成管理员的名字。

确认两个身份系统的用户是同一批人时（比如从 CAS 迁到 OIDC，用户名沿用工号），在新的登录方式上写 `linkProviders`，列出它可以使用哪些登录方式建的账号：

```yaml
- id: corp           # 新的 OIDC
  type: oidc
  linkProviders: [cas]
```

这样 `corp` 可以登进 `cas` 建的同名账号，账号仍然属于 `cas`。反过来也要互通时，在 `cas` 上再写 `linkProviders: [corp]`。被关联的登录方式配置了 `adminGroups` 时，它也会同步这个账号的管理员身份。

### 管理员

配置了 `adminGroups` 时，单点登录账号的管理员身份在每次登录时按组同步：在组里就是管理员，离开组下次登录就取消。没有配置时，管理员身份不变（第一次登录建号时为普通用户）。

### 应用角色

```yaml
roles:
  - { group: pay-team,  app: payment-gateway, role: editor }
  - { group: pay-leads, app: payment-gateway, role: owner }
  - { group: sre,       app: "*",             role: viewer }   # * 表示所有应用
defaultRoles:
  - { app: docs-site, role: viewer }
```

- 角色是 `viewer`（只读）、`editor`（编辑者）、`owner`（负责人）；
- 一个人命中多条规则时，同一个应用取最高的角色；
- 组名不区分大小写，按完整名字匹配：身份系统发来的是 DN（`cn=pay-team,ou=groups,dc=x`）或路径（`/dept/pay-team`）时，规则里也写完整的 DN 或路径。LDAP 按 `groupBaseDN` 搜到的组，`groupNameAttribute`（默认 `cn`）的值也算组名，所以 `groupBaseDN` 要指向只有管理员能建组的位置；
- 设 `shortGroupNames: true` 时，DN 和路径也按短名（`cn` 的值或最后一段）匹配，这是 1.3 及以前的行为。只在只有管理员能建组的身份系统上打开：否则任何人在任意位置建一个同名组（Keycloak 子组、AD 里委派出去的 OU）就能拿到对应的角色，包括管理员；
- `app` 写的应用不存在时忽略，应用建好后下次登录生效；`*` 只覆盖登录时已有的应用。

**同步规则**：每次登录时，按组重新计算这个人应有的角色。

- 由映射授予的角色会随组变化而升级、降级或删除；
- 管理员在控制台“成员与权限”里手动设置过的角色**优先**，同步不会改动；手动设置会把这一条变成手动管理；
- 同步不会让应用失去最后一位负责人，这种情况下保留原角色；
- 每次变化都写审计日志（`member.sso_sync`），新建账号记为 `user.sso_create`。

注意：同步只在登录时发生。一个人离开组后，在下次登录（或会话过期，默认 12 小时）之前，已有的会话仍然有效。要立即收回权限，请在控制台里手动调整。

## 密码登录与应急入口

`passwordLogin` 控制 Dbollo 自己的账号密码：

| 值 | 登录页 | 适用 |
| --- | --- | --- |
| `all` | 单点登录按钮 + 账号密码表单 | 过渡期，本地账号和单点登录并存 |
| `admins` | 单点登录按钮；账号密码表单收在“管理员用 Dbollo 密码登录”链接后面，只有管理员能用 | **推荐**。身份系统故障时，管理员仍能进来 |
| `off` | 只有单点登录 | 完全交给身份系统。身份系统故障时没有人能登录控制台（客户端拉取配置不受影响） |

LDAP 登录不受 `passwordLogin` 限制，它验证的是域账号密码。

建议保留 `admin` 账号作为应急入口，用强密码（`DBOLLO_ADMIN_PASSWORD`），平时不用。

## 退出登录

- OIDC：退出时跳到身份系统的 `end_session_endpoint`（带 `id_token_hint`），身份系统结束会话后回到 Dbollo 登录页。身份系统里要登记退出后返回地址 `{publicUrl}/login`；
- OAuth 2.0：配置了 `logoutUrl` 时同样跳转，否则只退出 Dbollo；
- CAS：跳到 `{serverUrl}/logout?service={publicUrl}/login`；
- LDAP：只退出 Dbollo。

暂不支持身份系统主动通知的单点退出（OIDC back-channel logout、CAS SLO 回调）：在身份系统退出不会立即结束 Dbollo 的会话。

## 多副本与反向代理

- 登录过程中的临时状态（state、nonce、PKCE）加密后放在浏览器 Cookie 里，用所有副本共享的主密钥加解密，所以从一个副本发起、回调落到另一个副本也没问题，不需要会话粘滞；
- 所有副本用同一份 `auth.yaml`；
- 用 OIDC、OAuth2 或 CAS 时必须设置 `publicUrl`，填用户在浏览器里打开的地址（反向代理对外的地址），所有副本填同一个值。登录状态 Cookie 在 HTTPS（包括代理传来 `X-Forwarded-Proto: https`）下带 `Secure`；
- Dbollo 访问身份系统时遵循 `HTTPS_PROXY` / `NO_PROXY` 环境变量。内网身份系统请加到 `NO_PROXY`。

## 安全设计

- OIDC / OAuth2 一律使用授权码 + PKCE（S256），带一次性的 `state`；OIDC 再校验 `nonce`、签名、颁发者、受众和有效期；
- CAS 的 service 地址里带 `state`，别人的票据不能在你的浏览器里完成登录；
- 登录状态 Cookie：AES-GCM 加密、HttpOnly、`SameSite=Lax`、只在 `/api/auth/` 下发送、10 分钟过期、只能用一次；
- 回调完成后跳回的地址只能是控制台内部路径（拒绝 `//evil.com`、`https://...`、`/api/...`）；
- 会话 Cookie 仍是 HttpOnly + `SameSite=Strict`。因为回调来自身份系统的站点，回调页用一个同站跳转进入控制台，保证 Strict Cookie 在下一个请求里生效；
- LDAP 过滤器转义用户名、拒绝空密码、用户名或密码错误时返回相同提示；
- 同名本地账号默认不能被接管，本地管理员不会被组规则降级；另一个登录方式的同名账号也默认不能被接管（`linkProviders`）；
- 组按完整的 DN 或路径匹配，不按短名；OIDC 用邮箱作用户名时要求 `email_verified`，ID Token 和用户信息都必须带 `sub`；
- 密钥可以只通过环境变量传入，不必写进配置文件；登录方式列表接口只返回 `id`、类型和名字。

## 排错

登录失败时，登录页会显示原因，服务端日志也会记一行 `sign-in via <id> failed: ...`。常见情况：

| 提示 | 原因 |
| --- | --- |
| 连不上身份系统 | `issuer` 写错、Dbollo 访问不到身份系统（内网 DNS、代理、证书）。注意 `issuer` 必须和发现文档里的 `issuer` 完全一致，包括末尾的 `/` |
| 用授权码换令牌失败：invalid_client | Client ID 或 Secret 不对，或 `authStyle` 需要改成 `header` / `params` |
| 用授权码换令牌失败：invalid_grant | 回调地址和身份系统里登记的不一致；或者授权码已用过（刷新了回调页） |
| 身份系统没有返回用户名 | `usernameAttribute` 声明不存在。打开身份系统的令牌调试工具看实际有哪些声明 |
| 登录状态不匹配 / 已过期 | 在登录页停留超过 10 分钟，或浏览器拦截了 Cookie；从登录页重新开始即可 |
| 你的账号没有使用 Dbollo 的权限 | 不在 `allowedGroups` 里；检查 `groupsAttribute` 是否真的读到了组 |
| 用户名已被 Dbollo 本地账号占用 | 见[同名的本地账号](#同名的本地账号) |
| CAS 票据校验失败：INVALID_SERVICE | CAS 里登记的 `serviceId` 匹配不到 Dbollo 的回调地址 |
| LDAP 服务账号绑定失败 | `bindDN` / `bindPassword` 不对 |
| LDAP 里有多个同名用户 | `userFilter` 太宽，加上 `objectClass` 等条件 |

组没生效时，先确认身份系统确实把组发给了 Dbollo：OIDC 检查 ID Token 或用户信息里的声明名；CAS 检查属性释放策略；LDAP 用 `ldapsearch` 按相同的过滤器查一遍。

## 本地试用与测试

[`deploy/sso-dev`](../deploy/sso-dev) 里有一套测试用的身份系统：Keycloak（OIDC）、Apereo CAS 和 OpenLDAP，带 alice / bob / carol 三个用户和几个组。

```bash
cd deploy/sso-dev
docker compose up -d
KEYCLOAK_SECRET=dbollo-dev-secret LDAP_BIND_PASSWORD=dbollo-bind \
  go run ../../server/cmd/dbollo -demo -auth-config auth.yaml
# 打开 http://localhost:8080，用 alice / alice123、bob / bob123 登录
```

`./run.sh` 会自动起好这些服务和 Dbollo，再像浏览器一样逐个走一遍登录、自动建号、组映射、手动角色优先、退出（确认身份系统的会话也结束了）以及各种拒绝情况，共 30 项检查。CI 每次推送都会跑它。

单元测试不依赖外部服务：`server/internal/sso/ssotest` 是一个假的 OIDC + CAS 服务器，`go test ./...` 会用它测完整的登录流程和各种攻击情况（伪造回调、state 不匹配或重放、nonce 不对、跳转到外部地址等）。LDAP 测试在设置了 `DBOLLO_TEST_LDAP_URL` 时运行。

## 已知限制

- 不支持 SAML 2.0；
- 不支持身份系统主动推送的单点退出（back-channel logout、CAS SLO）；
- 组和角色只在登录时同步，不会定时从身份系统拉取；
- 不同步身份系统里已删除或停用的用户：这些人无法再登录，但 Dbollo 里的账号和已有会话（最长 12 小时）仍在。需要立即生效时，管理员在“用户与环境”里停用或删除这个账号：已有会话马上失效，之后单点登录也进不来，删除的账号不会被自动重新创建；
- LDAP 登录没有按账号的失败次数限制，依赖 LDAP / AD 自己的账号锁定策略；每个副本会限制同一地址反复输错；
- 修改 `auth.yaml` 需要重启 Dbollo。

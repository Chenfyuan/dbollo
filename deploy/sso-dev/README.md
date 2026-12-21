# 单点登录实测

用真实的 Keycloak（OIDC）、Apereo CAS 和 OpenLDAP 测试 Dbollo 的单点登录。配置说明见 [docs/SSO.md](../../docs/SSO.md)（[English](../../docs/SSO.en.md)）。

```bash
./run.sh        # 约 1 分钟：起三个身份系统和 Dbollo，像浏览器一样逐个登录并检查
./run.sh down   # 删除容器和临时文件
```

需要 Docker Compose、Go 和 curl。会占用端口 8080（Dbollo）、8081（Keycloak）、8444（CAS）、3389（LDAP）。CI 每次推送都会跑。

只想手动试试：

```bash
docker compose up -d
KEYCLOAK_SECRET=dbollo-dev-secret LDAP_BIND_PASSWORD=dbollo-bind \
  go run ../../server/cmd/dbollo -demo -auth-config auth.yaml
```

打开 http://localhost:8080，登录页会有 Keycloak、CAS 两个按钮和 LDAP 表单；管理员 `admin / admin123` 在“管理员用 Dbollo 密码登录”后面。

## 测试账号

三个身份系统里是同一批用户和组（Keycloak 的管理后台是 http://localhost:8081，`admin / admin`）：

| 用户 | 密码 | 组 | 在 Dbollo 里 |
| --- | --- | --- | --- |
| alice | alice123 | dbollo-admins、staff | 管理员 |
| bob | bob123 | pay-team、staff | payment-gateway 编辑者，其他应用只读（Keycloak 的 `defaultRoles`） |
| carol | carol123 | 无 | LDAP 拒绝（`allowedGroups: [staff]`），Keycloak 下所有应用只读 |

文件：

- `auth.yaml`：Dbollo 的单点登录配置，三种方式各一个
- `docker-compose.yml`：三个身份系统
- `keycloak/dbollo-realm.json`：领域、客户端 `dbollo`（密钥 `dbollo-dev-secret`）、组映射器和用户
- `cas/`：CAS 配置、用户属性和服务登记（只放行 `http://localhost:8080` 的回调和登录页）
- `ldap/50-dbollo.ldif`：用户和 `groupOfNames` 组；只读绑定账号 `cn=dbollo,dc=example,dc=org` / `dbollo-bind`
- `e2e/`：端到端检查程序

这些都是测试用的固定密码，没有开 TLS，不要用于生产。

## 检查了什么

`e2e/main.go` 用带 Cookie 的 HTTP 客户端走真实的登录页面，共 30 项：

- **OIDC**：自动建号和来源、`adminGroups` 成为管理员、显示名、组映射到应用角色、`defaultRoles: *`、单点登录账号不能改密码；在 Keycloak 里把 bob 移出 pay-team 后再登录，角色降级，而控制台里手动设置的角色保留；退出时跳到 Keycloak 的 end_session（带 `id_token_hint`），回到登录页后 Keycloak 也要求重新输密码
- **CAS**：`memberOf` 里的 DN 取 `cn` 匹配组、成为管理员、退出后 CAS 会话也结束
- **LDAP**：用户名统一小写、密码错误和空密码返回 401、过滤器注入无效、不在 `allowedGroups` 里返回 403
- **密码登录和防伪**：`passwordLogin: admins` 下普通本地用户被拒、管理员可登录；没有从 Dbollo 发起的回调被拒绝；登录请求带 PKCE（S256）和 nonce

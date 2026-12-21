# Security Policy · 安全策略

## Supported versions · 支持的版本

| Version · 版本 | Supported · 是否支持 |
| --- | --- |
| `main` and the latest 1.x release · `main` 与最新的 1.x 版本 | ✅ |
| Older versions · 更早的版本 | ❌ |

## Reporting a vulnerability · 报告漏洞

**Please do not report security issues in public issues, pull requests or discussions.**

Report them privately through GitHub: open the repository's **Security** tab and choose **Report a vulnerability**. If that option is not available, contact the maintainer privately through their GitHub profile and ask for a private channel before sharing details.

Please include:

- the affected version (`dbollo -version`) and storage (SQLite / MySQL / PostgreSQL)
- what an attacker can do and what access they need
- steps or a minimal proof of concept to reproduce it

We will acknowledge your report, keep you updated while we work on a fix, and credit you in the release notes unless you prefer otherwise.

**请不要在公开的 Issue、Pull Request 或讨论区报告安全问题。**

请通过 GitHub 私下报告：打开仓库的 **Security** 页签，选择 **Report a vulnerability**。如果没有这个选项，请通过维护者的 GitHub 主页私下联系，先约定私密渠道再提供细节。

请尽量提供：

- 受影响的版本（`dbollo -version`）和存储（SQLite / MySQL / PostgreSQL）
- 攻击者能做到什么，需要什么前提权限
- 复现步骤或最小的验证代码

我们会确认收到你的报告，修复过程中同步进展，并在发布说明中致谢（如果你不希望署名，请告诉我们）。

## Deployment hardening · 部署加固

- Set `DBOLLO_ADMIN_PASSWORD`, or replace the one-time `admin` password printed on first start; never run `-demo` in production · 设置 `DBOLLO_ADMIN_PASSWORD`，或尽快换掉首次启动日志里的一次性密码；生产环境不要用 `-demo`
- Mark production environments as protected and grant editor there only to the people who change production · 把生产环境设为受保护环境，只给真正改生产的人授权编辑
- Disable or delete accounts of people who leave · 有人离开时及时停用或删除账号
- Back up the master key and keep it apart from database backups, or keep it in Vault / AWS KMS, and add an offline recovery key ([docs/KEYS.en.md](docs/KEYS.en.md)) · 备份主密钥并与数据库备份分开存放，或放在 Vault / AWS KMS，并加一把离线恢复密钥（[docs/KEYS.md](docs/KEYS.md)）
- Put Dbollo behind TLS; do not expose the console to the internet without need · 通过 TLS 访问，非必要不要把控制台暴露到公网
- Require client tokens for applications that read secrets · 读取敏感配置的应用开启客户端鉴权
- Give access tokens the smallest scope and environment they need · 访问令牌只授予所需的最小权限和环境

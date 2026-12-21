# 参与贡献 Dbollo

[English](CONTRIBUTING.md) · 简体中文

感谢你愿意帮忙。问题反馈、文档修正、测试和代码都欢迎。

## 开始之前

- **报告问题**：提一个 Issue，写清版本（`dbollo -version`）、存储（SQLite / MySQL / PostgreSQL）、复现步骤和你期望的结果。
- **新功能**：请先开 Issue 说明想解决的问题。写代码之前先对齐设计，能省下大家的时间。
- **安全问题**：不要提公开 Issue，请看 [SECURITY.md](SECURITY.md)。

## 开发环境

| 部分 | 需要 |
| --- | --- |
| 服务端与控制台 | Go 1.26+、Node.js 20+ |
| Java SDK | JDK 17+、Maven 3.9+ |
| Python SDK | Python 3.10+ |
| Node.js SDK | Node.js 20+ |
| 高可用测试（可选） | 一个可以建库的 MySQL 8 或 PostgreSQL 13+ |

```bash
git clone https://github.com/Chenfyuan/dbollo.git
cd dbollo
make build                  # 先构建控制台，再编译 bin/dbollo
./bin/dbollo -demo          # http://localhost:8080，admin / admin123（仅演示模式）

# 控制台热更新开发
cd web && npm ci && npm run dev
```

## 代码在哪里

| 路径 | 内容 |
| --- | --- |
| `server/internal/core` | 领域逻辑：发布、灰度、审批、公共命名空间、发布管控、权限、审计、Webhook |
| `server/internal/httpapi` | HTTP 接口、SSE / 长轮询、指标 |
| `server/internal/formats` | 格式解析、JSON Schema 校验、差异与合并 |
| `server/sdk/dbollo` | Go SDK |
| `sdk/java`、`sdk/python`、`sdk/node` | 其他 SDK |
| `web` | React + TypeScript 控制台 |
| `docs/DESIGN.md` | 设计文档 |

## 提交改动

1. 从 `main` 拉分支。
2. 一个 PR 只做一件事，大改动拆成几步更好审。
3. 为改动补充或更新测试。涉及存储的行为要在 SQLite 上通过，必要时也在 MySQL 和 PostgreSQL 上通过。
4. 跑你改到的部分的检查：

   ```bash
   make test              # go vet、带竞态检测的 Go 测试、控制台类型检查与单元测试
   make test-postgres     # 或 make test-mysql，改了存储或集群逻辑时
   make test-java         # 改 SDK 时对应跑 make test-python / make test-node
   ```

5. 行为变了就同步文档：各语言 README（四种语言尽量一起改，来不及翻译的在 PR 里说明）、`docs/DESIGN.md`、SDK 的 README，以及 `CHANGELOG.md` 的「未发布」部分。
6. 向 `main` 提 PR 并填写模板。CI 共 9 个任务，需要全部通过。

## 代码风格

- **Go**：`gofmt`、`go vet` 无告警。优先用标准库，新增依赖需要在 PR 里说明理由。
- **TypeScript**：严格模式，`tsc -b` 无错误，风格与周边组件保持一致。
- **Java / Python / Node SDK**：不引入第三方运行时依赖。四个 SDK 的接口保持一致，本地缓存文件格式保持互通。
- **数据库变更**：新增迁移，不修改旧迁移，并保证三种数据库都能执行。
- **兼容性**：`/v1/*` 客户端接口和缓存文件格式已被线上应用使用，改动必须向后兼容。

## 提交信息

简短说明改了什么，带类型前缀：`feat:`、`fix:`、`docs:`、`test:`、`refactor:`、`chore:`，中英文都可以。

```
fix: 回滚时选择「保留灰度」不再结束灰度
```

## 发版

推送一个形如 `v1.1.0` 的标签，或在 GitHub 网页上新建 Release 并新建标签即可。Release 工作流会先跑测试，再打出 linux/amd64、linux/arm64、darwin/amd64、darwin/arm64、windows/amd64 五个平台的包和 `SHA256SUMS`，挂到对应的 Release 上（不存在就自动创建）。带连字符的标签（如 `v1.1.0-rc.1`）标记为预发布。要重新打某个版本，手动运行 Release 工作流并填入标签。每次推送到 `main` 也会打一份包，放在那次运行的 Artifacts 里。

同一个标签还会触发 Publish 工作流：先跑完整 CI，再把 Java SDK 发到 Maven Central、Python SDK 发到 PyPI、Node.js SDK 发到 npm，把 linux/amd64 + linux/arm64 镜像推到 `ghcr.io/chenfyuan/dbollo`。SDK 的版本号取自标签（`scripts/set-sdk-version.sh`），预发布标签只推镜像。手动运行 Publish 工作流默认是演练，只构建和检查、不上传。第一次发布前要配置的账号和授权见 [docs/PUBLISHING.md](docs/PUBLISHING.md)。

## 许可证

提交贡献即表示你同意贡献内容以 [Apache License 2.0](LICENSE) 授权，与本项目一致。

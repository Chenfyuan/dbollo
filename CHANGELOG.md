# 更新日志

本项目遵循[语义化版本](https://semver.org/lang/zh-CN/)。

## [未发布]

### 新增

- Java SDK（`sdk/java`，Java 17+，零第三方依赖）：SSE 实时推送并自动退回长轮询、ETag 兜底校验、本地缓存（与 Go SDK 格式互通）、变更回调、灰度标签、访问令牌
- Spring Boot Starter：作为 `PropertySource` 注入，YAML / JSON 命名空间展开，`@Value` 与 `@ConfigurationProperties` 热更新，`DbolloConfigChangedEvent`；支持 Spring Boot 3 与 4
- CI 增加 Java SDK 测试（Java 17 + Spring Boot 3.5、Java 21 + Spring Boot 4.2，均对真实服务端运行集成测试）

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

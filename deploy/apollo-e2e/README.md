# Apollo 导入实测

用真实的 Apollo 2.4.0 测试 `dbollo import-apollo`。用法见主 README 的[从 Apollo 迁移](../../README.zh-CN.md#从-apollo-迁移)。

```bash
./run.sh        # 约 3 分钟：起 Apollo、造数据、导入、比对
./run.sh down   # 删除容器、数据卷和临时文件
```

需要 Docker Compose、Go、curl、jq 和带 pyyaml 的 Python 3。会占用端口 13306（MySQL）、18070（Portal）、18080 / 18081（DEV / PRO 配置服务）、18888 / 18889（两个 Dbollo）。

## 做了什么

1. `docker-compose.yml` 起一个 MySQL 和两套 Apollo 服务（DEV、PRO 各一套 config + admin service，共用一个 Portal）。建库脚本从 Apollo 仓库的 v2.4.0 下载，另外建一个只读账号 `reader` 给 `--apollo-db` 用。
2. `seed.sh` 通过 Portal 造数据，并创建一个 Open API token：

   | 应用 | 内容 |
   | --- | --- |
   | InfraCommon | 公共命名空间 `TEST1.redis`（properties）和 `TEST1.logging.yaml`（yaml） |
   | SampleApp | `application`（含密码、多行值、空值）、`datasource.json`、`rules.yaml`、`banner.txt`、`layout.xml`、`legacy`（含带空格的 key）；PRO 多一个集群 `SHAJQ`；关联 `TEST1.redis` 并在 PRO 覆盖 `redis.host`；DEV 有一处未发布的修改；PRO 的 `application` 有灰度分支 |
   | order-service | `application`；关联 `TEST1.redis`（不覆盖）和 `TEST1.logging.yaml`（PRO 覆盖） |
   | EmptyApp | 什么都没发布 |

3. 用 Open API 导入 :18888（先预览，再导入，再跑一次确认无变化），用 ConfigDB 导入 :18889。
4. `verify.py` 对每个命名空间实例，比较 Apollo 配置服务（`/configs/{appId}/{cluster}/{ns}`）和 Dbollo 客户端接口返回的配置，JSON / YAML 解析后再比。

## 结果

35 个命名空间实例里 33 个完全一致。另外 2 个是预期的差异：

- `SampleApp/DEV/default/legacy`：key `old key with spaces` Dbollo 存不了，用 `--skip-invalid-keys` 跳过了；
- `order-service/PRO/default/TEST1.logging.yaml`：Apollo 里关联层发布的 YAML 整篇替换公共层，Dbollo 深度合并，公共层的 `appenders`、`pattern` 保留了下来。

结果文件在 `work/` 下：`openapi-report.json`、`verify-openapi.txt`、`verify-configdb.txt`、`snapshot.json`（快照里是明文配置）。

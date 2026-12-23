# 发布 SDK 和 Docker 镜像

推送 `vX.Y.Z` 标签后，[Publish 工作流](../.github/workflows/publish.yml) 会先跑完整 CI，全部通过后再发布：

| 内容 | 发布到 | 名称 | 认证方式 |
| --- | --- | --- | --- |
| Java SDK | Maven Central | `io.github.chenfyuan.dbollo:dbollo-client`、`dbollo-spring-boot-starter` | Central Portal 用户令牌 + GPG 签名（Central 目前不支持免令牌发布） |
| Python SDK | PyPI | `dbollo` | Trusted Publishing（OIDC，不存令牌） |
| Node.js SDK | npm | `dbollo` | Trusted Publishing（OIDC，带 provenance）；只有第一次需要令牌 |
| Docker 镜像 | GitHub 容器镜像仓库 | `ghcr.io/chenfyuan/dbollo` | 工作流自带的 `GITHUB_TOKEN` |
| Docker 镜像（可选） | Docker Hub | `<你的用户名>/dbollo` | Docker Hub 访问令牌 |

- 三个 SDK 的版本号都取自标签：`v1.2.0` 发出去就是 `1.2.0`，不用先手动改文件（要改可以用 `scripts/set-sdk-version.sh`）。
- 镜像打 `1.2.0`、`1.2`、`latest` 三个标签，包含 linux/amd64 和 linux/arm64。
- 带连字符的预发布标签（如 `v1.2.0-rc.1`）只推镜像，不打 `latest`，也不发 SDK。
- 同一个标签还会触发原来的 Release 工作流，挂上各平台的二进制包。
- Maven Central、PyPI、npm 上发出去的版本**删不掉、也不能用同一个版本号重发**。有问题只能发下一个补丁版本。
- 哪个仓库还没配好，这次发布就跳过它，不影响其他部分：Maven Central 看下面第 1 步的 4 个 Secrets 是否都在；PyPI 看仓库变量 `PUBLISH_PYPI` 是否为 `true`；npm 看有没有 `NPM_TOKEN` Secret 或仓库变量 `PUBLISH_NPM` 是否为 `true`。发布完成后，GitHub Release 的说明末尾会列出这次发了哪些、跳过了哪些。

## 第一次发布前要做的事

下面这些只有仓库主人能做，每一步都在你自己的浏览器里完成。密钥和令牌直接粘到 GitHub 的 Secrets 页面里，不要发到聊天或提交到仓库。

GitHub Secrets 页面：仓库 **Settings → Secrets and variables → Actions → New repository secret**（<https://github.com/Chenfyuan/dbollo/settings/secrets/actions>）。

### 1. Maven Central

1. 打开 <https://central.sonatype.com>，点 **Sign In**，选 **Continue with GitHub**，用 `Chenfyuan` 这个 GitHub 账号登录。用 GitHub 登录会自动得到已验证的命名空间 `io.github.chenfyuan`，`io.github.chenfyuan.dbollo` 在它下面，不用另外申请。登录后在 **Namespaces** 页面能看到它；如果没有，要联系 Central Support。
2. 打开 <https://central.sonatype.com/usertoken>，点 **Generate User Token**，填个名字、选有效期。弹窗里的 Username 和 Password 只显示一次，分别存成 GitHub Secrets：
   - `MAVEN_CENTRAL_USERNAME`
   - `MAVEN_CENTRAL_PASSWORD`
3. 在自己电脑上生成一个只用于签名的 GPG 密钥（会提示你设置密码）：

   ```bash
   gpg --quick-gen-key "Chenfyuan <你的邮箱>" rsa4096 sign 3y
   gpg --list-secret-keys --keyid-format long     # 记下 sec rsa4096/ 后面那串 KEYID
   gpg --keyserver keyserver.ubuntu.com --send-keys KEYID
   gpg --keyserver keys.openpgp.org --send-keys KEYID   # 可选，多传一个
   ```

   Central 只认主密钥签名，`--quick-gen-key ... sign` 生成的就是不带子密钥的签名主密钥。
4. 导出私钥，直接复制到 GitHub Secrets：

   ```bash
   gpg --armor --export-secret-keys KEYID
   ```

   - `MAVEN_GPG_PRIVATE_KEY`：上面命令输出的全部内容，包括 `-----BEGIN PGP PRIVATE KEY BLOCK-----` 那两行
   - `MAVEN_GPG_PASSPHRASE`：第 3 步设置的密码

### 2. PyPI

1. 在 <https://pypi.org> 注册或登录，按提示开启两步验证（PyPI 要求）。
2. 打开 <https://pypi.org/manage/account/publishing/>，在 **Add a new pending publisher** 里选 **GitHub**，填：

   | 字段 | 填写 |
   | --- | --- |
   | PyPI Project Name | `dbollo` |
   | Owner | `Chenfyuan` |
   | Repository name | `dbollo` |
   | Workflow name | `publish.yml` |
   | Environment name | `pypi` |

3. 点 **Add**。不需要任何令牌或 Secret。注意 pending publisher 不会占住名字，在第一次发布之前如果有人先注册了 `dbollo`，它就失效了，所以配好后尽快发布。
4. 在仓库 **Settings → Secrets and variables → Actions → Variables** 标签页点 **New repository variable**，名字 `PUBLISH_PYPI`，值 `true`。工作流没法自己判断 PyPI 那边配没配好，所以靠这个变量打开。

### 3. npm

npm 要求包已经存在才能配置 Trusted Publisher，所以第一次要用一个短期令牌，之后就不再需要。

1. 在 <https://www.npmjs.com> 注册或登录，开启两步验证。
2. 第一次发布前：右上角头像 → **Access Tokens** → **Generate New Token** → **Granular Access Token**，设置：
   - Expiration：7 天
   - Packages and scopes：**Read and write**，选 **All packages**（包还不存在，没法只选它）
   - 勾选 **Bypass two-factor authentication**（CI 里没法输验证码）

   生成后存成 GitHub Secret `NPM_TOKEN`。
3. 第一次发布成功后：
   1. 打开 <https://www.npmjs.com/package/dbollo/access>（包页面 → **Settings**），在 **Trusted Publisher** 里选 **GitHub Actions**，填：Organization or user `Chenfyuan`，Repository `dbollo`，Workflow filename `publish.yml`，Environment name `npm`。
   2. 删掉 GitHub 上的 `NPM_TOKEN` Secret，并在 npm 的 **Access Tokens** 页面撤销那个令牌。然后在仓库 **Settings → Secrets and variables → Actions → Variables** 加一个变量 `PUBLISH_NPM`，值 `true`，之后都走 Trusted Publisher。
   3. 建议在同一个设置页把 **Publishing access** 改成 “Require two-factor authentication and disallow tokens”，之后只有这个工作流能发布。

   npm 说明里写着：新配置的 Trusted Publisher 如果 2 天内没有成功发布过一次就会过期。所以如果第一次发布后很久才发下一版，可以在打下一个标签前再配置这一步。

### 4. GitHub 容器镜像仓库（ghcr.io）

发布前不用做任何事，工作流用自带的 `GITHUB_TOKEN` 推镜像。

第一次推送后镜像默认是**私有**的，要手动改成公开一次：打开 <https://github.com/Chenfyuan?tab=packages> → 点 `dbollo` → 右侧 **Package settings** → 最下面 **Danger Zone** 的 **Change visibility** → 选 **Public**，输入包名确认。改成公开后不能再改回私有。

### 5. Docker Hub（可选）

只想用 ghcr.io 就跳过这步。想同时推到 Docker Hub：

1. 登录 <https://hub.docker.com>，**Account settings → Personal access tokens → Generate new token**，权限选 **Read, Write, Delete**。只推镜像用 Read & Write 就够，但同步镜像页描述（见下）需要 Read, Write, Delete。
2. 存成 GitHub Secrets：`DOCKERHUB_USERNAME`（你的 Docker Hub 用户名）和 `DOCKERHUB_TOKEN`（刚生成的令牌）。

配了这两个 Secret，工作流会同时推 `docker.io/<用户名>/dbollo`；没配就只推 ghcr.io。

镜像页的介绍（Overview）和简短描述来自 [docs/DOCKERHUB.md](DOCKERHUB.md)，由 [Docker Hub description 工作流](../.github/workflows/dockerhub-description.yml) 同步：改了这个文件并推到 main 时自动运行，也可以在 **Actions → Docker Hub description → Run workflow** 手动运行。主 README 超过 Docker Hub 25,000 字节的上限，所以单独维护这份精简版。

### 6. 发布审批（可选）

工作流第一次运行时会自动创建 `pypi` 和 `npm` 两个环境。想在真正上传前再点一次确认，可以在 **Settings → Environments** 里给它们加 **Required reviewers**。

## 先演练

配好以后，可以先手动跑一次演练：**Actions → Publish → Run workflow**，标签填打算发的版本（如 `v1.2.0`，不必已存在），保持 **演练** 勾选。演练会跑完整 CI、打出带签名的 Maven Central 包、PyPI 的 sdist 和 wheel、`npm publish --dry-run`、多架构镜像和镜像冒烟测试，但不上传任何东西。

## 正式发布

在 GitHub 的 **Releases → Draft a new release** 里新建标签（如 `v1.2.0`）并发布，或者在本地推标签：

```bash
git tag v1.2.0 && git push origin v1.2.0
```

Maven Central 上传后要等校验和同步，通常十几分钟到半小时才能在 <https://central.sonatype.com/artifact/io.github.chenfyuan.dbollo/dbollo-client> 搜到。

某一项失败或被跳过时，修好原因或配好账号后，手动运行 Publish 工作流（**Actions → Publish → Run workflow**），填同一个标签（如 `v1.2.0`）并取消 **演练**。已经发出去的部分会自动跳过，只补发缺的；Docker 镜像会用同一份代码重新推一遍，Release 说明里的安装列表也会跟着更新。

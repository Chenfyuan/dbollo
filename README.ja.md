<p align="center">
  <img src="web/public/favicon.svg" width="96" alt="Dbollo logo" />
</p>

<h1 align="center">Dbollo</h1>

<p align="center">
  <b>バイナリ 1 つ、外部依存なし、ミリ秒単位でプッシュする分散設定センター</b><br/>
  Apollo の「アプリ / 環境 / クラスター / ネームスペース」モデルはそのままに、より軽いデプロイ、より速いプッシュ、より安全な本番変更を
</p>

<p align="center">
  <a href="https://github.com/Chenfyuan/dbollo/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Chenfyuan/dbollo/actions/workflows/ci.yml/badge.svg"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/license-Apache--2.0-blue.svg"></a>
  <img alt="Go" src="https://img.shields.io/badge/Go-1.26+-00ADD8.svg?logo=go&logoColor=white">
  <img alt="Java" src="https://img.shields.io/badge/Java-17+-E76F00.svg">
  <img alt="Python" src="https://img.shields.io/badge/Python-3.10+-3776AB.svg?logo=python&logoColor=white">
  <img alt="Node.js" src="https://img.shields.io/badge/Node.js-20+-339933.svg?logo=node.js&logoColor=white">
  <img alt="Storage" src="https://img.shields.io/badge/storage-SQLite%20%7C%20MySQL%20%7C%20PostgreSQL-4479A1.svg">
  <br/>
  <a href="https://central.sonatype.com/artifact/io.github.chenfyuan.dbollo/dbollo-client"><img alt="Maven Central" src="https://img.shields.io/maven-central/v/io.github.chenfyuan.dbollo/dbollo-client.svg?label=Maven%20Central"></a>
  <a href="https://pypi.org/project/dbollo/"><img alt="PyPI" src="https://img.shields.io/pypi/v/dbollo.svg"></a>
  <a href="https://www.npmjs.com/package/dbollo"><img alt="npm" src="https://img.shields.io/npm/v/dbollo.svg"></a>
  <a href="https://github.com/Chenfyuan/dbollo/pkgs/container/dbollo"><img alt="Docker image" src="https://img.shields.io/badge/image-ghcr.io%2Fchenfyuan%2Fdbollo-2496ED.svg?logo=docker&logoColor=white"></a>
</p>

<p align="center">
  <a href="README.md">English</a> ·
  <a href="README.zh-CN.md">简体中文</a> ·
  <b>日本語</b> ·
  <a href="README.ko.md">한국어</a>
</p>

<p align="center">
  <a href="#クイックスタート">クイックスタート</a> ·
  <a href="#機能">機能</a> ·
  <a href="#インストール">インストール</a> ·
  <a href="#クライアント-sdk">クライアント SDK</a> ·
  <a href="#dbollo-と-apollo-の比較">Apollo との比較</a> ·
  <a href="docs/SSO.en.md">シングルサインオン（英語）</a> ·
  <a href="docs/DESIGN.md">設計ドキュメント（中国語）</a>
</p>

---

Dbollo（大菠萝、「大きなパイナップル」の意）はマイクロサービス向けの設定センターです。[Apollo](https://github.com/apolloconfig/apollo) で広く支持されている 4 階層モデルと「下書き → 公開」の流れを引き継ぎつつ、運用でつまずきやすい点、つまりデプロイするコンポーネントの多さ、データベースのポーリングに頼るプッシュ、弱いグレーリリースと検証機能を設計し直しました。

- 🍍 **デプロイはファイル 1 つ**：Go で書かれ、SQLite と Web コンソールを内蔵。1 プロセスで全環境を管理します。JVM も Eureka も不要で、デフォルトでは MySQL も要りません。
- ⚡ **ミリ秒でプッシュ**：公開イベントをプロセス内から Server-Sent Events（SSE）で購読者へ直接届け、データベースをスキャンしません。2,000 接続が同時に購読しているとき、全員に届くまでの p99 は約 22 ms です。
- 🛡️ **本番変更をより安全に**：公開前の JSON Schema 検証、割合 / IP / ラベルによるグレーリリース、2 人承認、リリースウィンドウと変更凍結、任意バージョンへのロールバック、機密設定の暗号化。
- 🧩 **高可用性は必要になってから**：同じバイナリを MySQL か PostgreSQL につなぐだけで複数レプリカで動きます。レプリカ同士は直接通信しないので、レジストリやメッセージキューは不要です。

![コンソール概要](docs/screenshots/02-dashboard.png)

> コンソールの UI は現在、簡体字中国語のみです。

## 目次

- [なぜ Dbollo か](#なぜ-dbollo-か)
- [機能](#機能)
- [アーキテクチャ](#アーキテクチャ)
- [クイックスタート](#クイックスタート)
- [インストール](#インストール)
- [スクリーンショット](#スクリーンショット)
- [基本概念](#基本概念)
- [クライアント SDK](#クライアント-sdk)
- [設定パラメーター](#設定パラメーター)
- [運用](#運用)
- [パフォーマンス](#パフォーマンス)
- [Dbollo と Apollo の比較](#dbollo-と-apollo-の比較)
- [Apollo からの移行](#apollo-からの移行)
- [テスト](#テスト)
- [ディレクトリ構成](#ディレクトリ構成)
- [よくある質問](#よくある質問)
- [現状とロードマップ](#現状とロードマップ)
- [コントリビュート](#コントリビュート)
- [セキュリティ](#セキュリティ)
- [ライセンスと謝辞](#ライセンスと謝辞)
- [Star History](#star-history)

## なぜ Dbollo か

Apollo は中国で最も広く使われている設定センターの 1 つで、モデルの設計も優れていますが、運用では次のような問題がよく起こります（詳しい分析は中国語の[設計ドキュメント](docs/DESIGN.md#1-apollo-分析)を参照）。

| 課題 | Apollo の現状 | Dbollo のアプローチ |
| --- | --- | --- |
| デプロイが重い | Config Service、Admin Service、Meta Server、Eureka、Portal を環境ごとに用意。4 環境で最低 5 つのデータベース | バイナリ 1 つで全環境を管理。デフォルトは内蔵 SQLite |
| プッシュの遅延 | `ReleaseMessageScanner` がデフォルトで毎秒データベースをスキャンするため、遅延の下限が秒単位 | プロセス内イベントで購読者をミリ秒単位で起こす。レプリカ間はデータベースのイベントテーブル経由で約 30 ms |
| 公開時のガードレールが少ない | 形式がパースできるかだけを確認 | JSON Schema で型・範囲・必須キーを検証。不正な内容は公開できない |
| グレーリリースが粗い | IP、ラベル、AppId の完全一致 | 安定した割合バケット + IP / CIDR + インスタンスラベル |
| 機密設定 | 平文で保存・表示 | AES-256-GCM で暗号化保存、コンソールではマスク、閲覧は監査記録、トークンで読み出し |
| リリースのタイミング管理 | 予約公開、リリースウィンドウ、変更凍結がない | 3 つともあり、記録が残る緊急公開も可能 |

## 機能

**安全なリリース**

- **下書きと差分**：本番に影響を与えずに下書きを編集し、公開前に本番バージョンとの差分を確認できます。
- **公開前の検証**：ネームスペースごとに JSON Schema を設定でき、型・範囲・必須キーが合わなければ公開できません。
- **グレーリリース**：インスタンスの割合（安定バケット）、IP / CIDR、インスタンスラベルで対象を絞り、ワンクリックで全体展開や中止ができます。グレー中に全体公開することもでき、グレーを終了するか残すかを選べます。
- **メトリクスゲートと自動ロールアウト**：グレー中に Prometheus の指標や Alertmanager のアラートで判定し、悪化したら自動で取り消します。1% → 10% → 50% → 100% のように段階的に広げ、各段階でゲートを通過したら次へ進みます。監視が落ちても一時停止するだけで、誤って取り消しません（[説明](docs/GATES.en.md)、英語）。
- **2 人承認**：有効にすると公開は申請になり、別の人の承認が必要です。自己承認はできず、下書きを変更すると申請は自動的に失効します。
- **任意バージョンへのロールバック**：履歴を書き換えずに新しいバージョンとしてロールバックします。任意の 2 バージョンを比較できます。
- **リリース管理**：予約公開、環境ごとのリリースウィンドウ（日をまたぐ設定とタイムゾーンに対応）、アプリ単位 / 全体の変更凍結。ウィンドウ外や凍結中でも、オーナーは理由を記入すれば緊急公開でき、記録が残ります。

**設定モデル**

- **複数フォーマット**：properties、JSON、YAML、プレーンテキスト。表形式とテキストの編集をいつでも切り替えられます。
- **公開ネームスペース**：あるアプリが公開したネームスペースを他のアプリが関連付けて継承し、アプリ / 環境 / クラスターごとに一部を上書きできます。JSON / YAML は深くマージされ、マージ結果は公開側の Schema でも検証されます。
- **クラスターのフォールバック**：公開されていないクラスターは `default` クラスターの設定を使います。
- **環境の比較と同期**：2 つの環境やクラスターをキー単位で比較し、選んだキーを対象の下書きへコピーできます。
- **全体検索**：アプリや環境をまたいでキーと値を検索できます。

**リアルタイムプッシュとクライアント**

- **SSE プッシュ**：ミリ秒単位で配信し、Apollo 風のロングポーリングにも対応。ETag キャッシュにより変更がなければ 304 を返します。
- **4 つの公式 SDK**：Go、Java（Spring Boot Starter 付き）、Python（同期 + asyncio）、Node.js（TypeScript）。いずれもサードパーティのランタイム依存はありません。
- **ローカルキャッシュによるフォールバック**：サーバーが落ちていてもアプリはキャッシュから起動し、復旧後に自動で再接続します。キャッシュファイルの形式は SDK 間で共通です。
- **Spring Boot のホットリロード**：公開後に `@Value` と `@ConfigurationProperties` が自動更新されます。Spring Boot 3 / 4 に対応。

**セキュリティと監査**

- **機密設定の暗号化**：AES-256-GCM、コンソールではマスク表示、閲覧は監査記録。エンベロープ暗号化でデータキーはバージョン付き・オンラインでローテーション可能、マスターキーは HashiCorp Vault や AWS KMS にも置け、オフラインのリカバリーキーも追加できる（[鍵管理](docs/KEYS.en.md)、英語）。
- **環境ごとの権限**：管理者 + アプリごとのオーナー / 編集者 / 閲覧者。オーナーは環境ごとに調整できます。PRO のような保護環境では、編集者はオーナーに付与されるまで閲覧のみです。
- **アカウント管理**：管理者はアカウントの無効化・削除・ロック解除とパスワードのリセットができます。パスワードを続けて間違えると一時的にロックされます。既定のパスワードはなく、最初の管理者にはワンタイムパスワードが発行されます。
- **アクセストークン**：クライアント、Open API 読み取り、Open API 読み書きの 3 種類。1 つの環境に限定でき、検索・変更履歴・承認申請でもその環境しか見えません。
- **シングルサインオン**：OIDC / OAuth 2.0、CAS、LDAP / Active Directory。初回ログイン時にアカウントを自動作成し、グループを管理者とアプリのロールに対応付けます。パスワードログインは管理者だけの緊急用に残せます（[ガイド](docs/SSO.en.md)、英語）。
- **監査ログ**：すべての書き込み操作を記録。
- **信頼性の高い Webhook**：HMAC-SHA256 署名、変更と同じトランザクションで保存、失敗時は 7 回まで自動リトライ。コンソールで配信記録の確認と手動リトライができます。

**運用と高可用性**

- **設定不要のシングルノード**：デフォルトは SQLite。
- **複数レプリカによる高可用性**：MySQL 8 または PostgreSQL 13+ を使い、ロードバランサーの後ろに複数レプリカを置きます。データベースのリースでリーダーを選び、予約公開とクリーンアップを担当させ、落ちれば別のレプリカが引き継ぎます。
- **可観測性**：`/metrics` で Prometheus メトリクス、`/livez`・`/readyz` でプローブ。コンソールでオンラインのインスタンスと使用中のバージョンを確認できます。
- **エクスポートとインポート**：アプリ・環境単位で設定をファイルに書き出し、同じまたは別のインスタンスに取り込めます。誤って削除したアプリの復旧、クラスタの移行、災害対策に使えます。シークレットの値は既定では含まれず、パスフレーズで暗号化して書き出せます。インポートは事前確認ができ、承認や凍結のルールに従って公開します（[ガイド](docs/BACKUP.en.md)）。
- **デプロイ例**：Docker、3 レプリカの docker-compose、Kubernetes マニフェスト。

## アーキテクチャ

```mermaid
flowchart LR
  subgraph Clients[業務アプリ]
    SDK[Go / Java / Python / Node.js SDK<br/>SSE + ローカルキャッシュ]
    HTTP[任意の言語<br/>HTTP 取得 / ロングポーリング]
    CI[CI / スクリプト<br/>Open API]
  end
  subgraph Dbollo[dbollo プロセス]
    UI[Web コンソール<br/>React、バイナリに内蔵]
    API[管理 API / Open API<br/>/api/*]
    CAPI[クライアント API<br/>/v1/*]
    Core[ドメインサービス<br/>公開 / グレー / 承認 / 管理 / 権限]
    Hub[プッシュハブ<br/>プロセス内 pub/sub]
  end
  DB[(デフォルトは SQLite<br/>または MySQL / PostgreSQL)]
  WH[Webhook 受信側]
  Prom[Prometheus]

  UI --> API --> Core
  CI --> API
  SDK --> CAPI
  HTTP --> CAPI
  CAPI --> Core --> DB
  Core -- 公開イベント --> Hub -- SSE / ロングポーリングを起こす --> CAPI
  Core -- アウトボックス + HMAC 署名 --> WH
  Prom --> CAPI
```

複数レプリカ構成では、すべてのレプリカが同じバイナリ、同じデータベース、同じマスターキーで動きます。

```mermaid
flowchart LR
  C[アプリの SDK] --> LB[ロードバランサー<br/>Nginx / Ingress]
  LB --> N1[dbollo レプリカ 1]
  LB --> N2[dbollo レプリカ 2]
  LB --> N3[dbollo レプリカ 3]
  N1 & N2 & N3 --> DB[(MySQL / PostgreSQL)]
```

公開を処理したレプリカがイベント行を書き込み、他のレプリカは 100 ms ごとに新しいイベントを読んで自分の購読者を起こします。予約公開とクリーンアップは、データベースのリースで選ばれたリーダーが実行します。詳しくは[設計ドキュメント · 高可用性](docs/DESIGN.md#11-高可用)（中国語）を参照してください。

## クイックスタート

Go 1.26+ と Node.js 20+ が必要です。

```bash
git clone https://github.com/Chenfyuan/dbollo.git
cd dbollo
make build              # コンソールをビルドしてから bin/dbollo をコンパイル
./bin/dbollo -demo      # デモデータ付きで起動
```

<http://localhost:8080> を開き、`admin` / `admin123` でログインします。

`-demo` は空のデータベースに 3 つのサンプルアプリ（注文サービス、決済ゲートウェイ、商品検索）を投入します。公開履歴、進行中のグレーリリース、承認待ちの申請、公開ネームスペース `common.redis`、リリースウィンドウ、凍結、予約公開が含まれます。デモユーザー `lihua` と `wangfang` のパスワードはどちらも `demo1234` です。

別のターミナルで購読し、コンソールで値を変えて公開すると、プッシュが届く様子を確認できます。

```bash
curl -N "http://localhost:8080/v1/watch?app=order-service&env=PRO&ns=application:0"
```

## インストール

### リリースアーカイブ

```bash
make dist        # linux/amd64、linux/arm64、darwin/amd64、darwin/arm64、windows/amd64 を dist/ にクロスコンパイル
```

展開して `./dbollo` を実行します。ビルド済みのアーカイブは各 [GitHub Release](https://github.com/Chenfyuan/dbollo/releases) に添付されます。`main` へ push するたびに Release ワークフローでもビルドされ、その実行の Artifacts からダウンロードできます。

### Docker

1.2.0 以降、リリースごとに linux/amd64 と linux/arm64 のイメージを GitHub Container Registry に公開しています。非 root ユーザーで動き、サイズは約 38 MB です。

```bash
docker run -d --name dbollo -p 8080:8080 -v dbollo-data:/data \
  -e DBOLLO_ADMIN_PASSWORD='強いパスワードに変更' ghcr.io/chenfyuan/dbollo:1.4.0
```

タグは `1.4.0`（正確なバージョン）、`1.4`（そのマイナーバージョンの最新パッチ）、`latest` です。自分でビルドする場合はマルチステージの [Dockerfile](Dockerfile) を使います。

```bash
docker build -t dbollo .
```

### Docker Compose で 3 レプリカ

[deploy/compose](deploy/compose/docker-compose.yml) は PostgreSQL + 3 レプリカ + Nginx の構成です。

```bash
cd deploy/compose
export DBOLLO_MASTER_KEY=$(openssl rand -hex 32)   # 必ず保管すること。機密設定はこのキーで暗号化される
docker compose up -d --build
docker compose logs dbollo-1 dbollo-2 dbollo-3 | grep -A3 one-time   # admin のワンタイムパスワード
# http://localhost:8080 を開き、admin でログインして自分のパスワードを設定
```

MySQL 8.0.13+ を使う場合は `db` サービスを差し替え、`DBOLLO_DB` を `mysql://dbollo:dbollo@db:3306/dbollo` にします。

### Kubernetes

[deploy/kubernetes/dbollo.yaml](deploy/kubernetes/dbollo.yaml) には 3 レプリカの Deployment、Service、PodDisruptionBudget、Ingress（SSE 用にプロキシのバッファリングを無効化）が含まれます。データベースは既存の MySQL か PostgreSQL を使います。

```bash
kubectl create namespace dbollo
kubectl -n dbollo create secret generic dbollo \
  --from-literal=master-key=$(openssl rand -hex 32) \
  --from-literal=db='postgres://dbollo:PASSWORD@postgres.example:5432/dbollo?sslmode=require' \
  --from-literal=admin-password='強いパスワード'   # 任意。未設定ならワンタイムパスワードがいずれかの Pod のログに出力されます
# マニフェストは ghcr.io/chenfyuan/dbollo を使う。クラスターから ghcr.io に届かない場合は image を自分のレジストリに書き換える
kubectl -n dbollo apply -f deploy/kubernetes/dbollo.yaml
```

> このマニフェストはシングルノードの k3s（Kubernetes 1.34）にそのままデプロイして実測しました。Pod の削除、プロセスの強制終了、レプリカのフリーズ、ローリングアップデートのいずれでも、クライアントは自動で別のレプリカに切り替わり、最終的に設定は一致しました。結果は[デプロイ実測レポート](docs/DEPLOY-TEST.en.md)を参照してください。複数ノード、Ingress、クラウドのロードバランサーはまだ試していないので、使う前にお使いのクラスターに合わせて確認してください。

### 手動で複数レプリカを構成

すべてのレプリカに同じ `DBOLLO_DB` と `DBOLLO_MASTER_KEY` を設定し、ロードバランサーの後ろに置きます。

```bash
export DBOLLO_DB='postgres://dbollo:PASSWORD@db.internal:5432/dbollo'   # または mysql://dbollo:PASSWORD@db.internal:3306/dbollo
export DBOLLO_MASTER_KEY=$(openssl rand -hex 32)                         # 全レプリカで同一にすること
./bin/dbollo -node-id dbollo-1                                            # マシンごとに 1 つ起動
```

管理者は `GET /api/cluster` で各レプリカの状態と現在のリーダーを確認できます。

### 本番導入チェックリスト

- [ ] `DBOLLO_ADMIN_PASSWORD` を設定する。または初回起動ログのワンタイムパスワードでログインし、自分のパスワードを設定する
- [ ] 本番環境を保護環境にし、本番を変更する人にだけ編集権限を付与する
- [ ] シングルサインオンを使う場合は、[認証設定](docs/SSO.en.md)で `publicUrl`（OIDC・OAuth2・CAS では必須）と `passwordLogin: admins` を設定し、`admin` を緊急用に残す
- [ ] マスターキー（`master.key` ファイルまたは `DBOLLO_MASTER_KEY`）をバックアップするか、`-kms` で Vault / AWS KMS に置く。`-recovery-public-key` でオフラインのリカバリーキーも追加する。どちらもないと暗号化された機密設定は復号できない（[鍵管理](docs/KEYS.en.md)）
- [ ] リバースプロキシで `/v1/watch` のバッファリングを無効にし（Nginx：`proxy_buffering off;`）、読み取りタイムアウトをサーバーの 20 秒ハートビートより長くする
- [ ] PRO などの保護環境で公開承認を有効にし、必要に応じてリリースウィンドウを設定する
- [ ] Prometheus で `/metrics` を収集し、ロードバランサーのヘルスチェックに `/readyz`（Kubernetes の liveness は `/livez`）を使い、`dbollo_db_up` でアラートを出す
- [ ] 高可用性が必要なら MySQL / PostgreSQL を使い、データベース自体もレプリケーションやマネージドサービスで冗長化する

### コンソールの開発

```bash
./bin/dbollo -demo                 # バックエンドは :8080
cd web && npm ci && npm run dev    # Vite 開発サーバー。/api と /v1 をプロキシ
```

## スクリーンショット

| 設定の編集（下書き、差分、機密値のマスク） | 公開履歴（任意バージョンへのロールバック） |
| --- | --- |
| ![設定](docs/screenshots/03-namespace-items.png) | ![履歴](docs/screenshots/04-history.png) |

| グレーリリース（割合 + ラベル） | オンラインのインスタンス |
| --- | --- |
| ![グレー](docs/screenshots/05-gray.png) | ![インスタンス](docs/screenshots/06-instances.png) |

| 環境の比較と同期 | 公開承認 |
| --- | --- |
| ![比較](docs/screenshots/09-compare.png) | ![承認](docs/screenshots/08-requests.png) |

| リリース管理（変更凍結、予約リリース） | ダークテーマ |
| --- | --- |
| ![リリース管理](docs/screenshots/13-release-controls.png) | ![ダークテーマ](docs/screenshots/03-namespace-items-dark.png) |

| ユーザーとアカウントの状態 | 環境ごとの権限 |
| --- | --- |
| ![ユーザーとアカウントの状態](docs/screenshots/17-users.png) | ![環境ごとの権限](docs/screenshots/18-env-permissions.png) |

その他は [docs/screenshots](docs/screenshots) にあります（公開ネームスペース、アプリ設定、アカウント設定、Webhook 配信記録など）。

## 基本概念

```
アプリ (App)
 └─ 環境 (Env)：DEV / FAT / UAT / PRO。追加可能、保護環境に設定可能
     └─ クラスター (Cluster)：default、shanghai など。未公開なら default にフォールバック
         └─ ネームスペース (Namespace)：application、risk-rules など
             ├─ 下書き：いつでも編集でき、本番には影響しない
             ├─ リリース：公開ごとに不変のバージョンを作成
             ├─ グレー：本番バージョンと並存し、ルールに合う一部のインスタンスに適用
             └─ 公開 / 関連付け：他のアプリが公開ネームスペースを関連付け、上書き分だけを持つ
```

典型的な変更の流れは **下書きを編集 → 差分を確認 → 公開（グレーや予約は任意）→ 観察 → 全体展開またはロールバック** です。承認が必要なネームスペースでは、公開が「申請 → 別のオーナーが承認」に変わります。リリースウィンドウや凍結が設定された環境では、ウィンドウ外や凍結中の公開（ロールバックやグレーの全体展開を含む）はブロックされますが、オーナーは理由を記入して緊急公開できます。

### ユーザーと権限

| 誰が | できること |
| --- | --- |
| 管理者 | すべてのアプリのすべての操作。ユーザーと環境の管理 |
| アプリのオーナー | アプリ内の全環境での全操作：メンバー、ネームスペース、トークン、承認、リリース管理 |
| アプリの編集者 | 保護環境以外でのドラフト編集とリリース |
| アプリの閲覧者 | 設定と履歴の閲覧。機密値はマスクされたまま |

**保護環境**（既定では PRO）では、アプリの編集者は閲覧のみです。オーナーは「アプリ設定 → メンバーと権限」の「調整」で、その環境での編集権限を個別に付与できます。環境ごとの付与はその環境でアプリのロールを置き換えるので、逆に UAT で編集者を閲覧のみにしたり、DEV で閲覧者に編集させたりもできます。どの環境を保護するかは管理者が「ユーザーと環境」で設定します。

アカウント：

- **初回起動**：`DBOLLO_ADMIN_PASSWORD` を設定しない場合、`admin` のワンタイムパスワードがサーバーログに出力され、初回ログインで自分のパスワードに変更する必要があります。`admin123` を使うのは `-demo` だけです。
- **無効化**：すぐにすべてのログインが終了し、ログインできなくなります。メンバー情報は残るので、有効化すれば元に戻ります。
- **削除**：すぐにログアウトされ、すべてのアプリから外れます。監査ログ・リリース・承認には名前が残り、そのユーザー名を別の人に割り当てることはできません。アプリの唯一のオーナーは、先に引き継ぎが必要です。
- **パスワードのリセット**：管理者が指定するか自動生成（1 回だけ表示）し、次回ログイン時の変更を必須にできます。ロックも解除され、既存のログインは終了します。
- **ロック**：パスワードを 5 回続けて間違えると 15 分ロックされます（`DBOLLO_LOGIN_MAX_FAILURES`、`DBOLLO_LOGIN_LOCK_MINUTES`）。管理者は早めに解除できます。各レプリカは、多数のアカウントで失敗を繰り返すアドレスも制限します。
- **最後の管理者のパスワードを失くしたら**：データベースに接続できる場所で `dbollo reset-password -user admin`（サーバーと同じ `-data` か `-db` を指定）を実行します。ワンタイムパスワードが表示され、アカウントは有効化・ロック解除されます。

### 公開ネームスペース

アプリ A がネームスペースを公開に設定し（名前は全体で一意なので、`common.redis` のように接頭辞を付けることを推奨）、アプリ B がコンソールでそれを関連付けると：

- B のクライアントはいつも通り `common.redis` を購読し、**公開設定に B の上書きをマージした結果**を受け取ります。SDK の変更は不要です。
- マージのルール：properties はキー単位で上書き。JSON / YAML はオブジェクトを再帰的にマージし、配列とスカラーは丸ごと置き換え。text は上書きがあれば全文を置き換え。
- A が `common.redis` を公開すると、関連付けたすべてのアプリのクライアントにプッシュされます。B が自分の上書きを公開しても影響は B だけです。
- グレーリリースも有効です。A が公開設定をグレー公開すると、B のインスタンスは A のグレールールで判定されます。
- 公開ネームスペースの JSON Schema はマージ後の結果も検証するため、B が規則に反する上書きを公開することはできません。
- 関連付けが残っている公開ネームスペースは、削除することも通常のネームスペースに戻すこともできません。

### リリース管理

| 機能 | 説明 |
| --- | --- |
| 予約公開 | 10 秒後から 90 日以内の時刻を指定。公開されるのは予約時に確定した変更で、その後の下書き編集は影響しません。予定時刻より前に誰かが公開した場合、他人の変更を上書きしないよう予約は自動的に無効になります。承認が必要なネームスペースでは、承認後に申請した時刻で公開されます |
| リリースウィンドウ | オーナーが環境ごとに、公開できる曜日と時間帯を設定。日をまたぐ設定（金曜 22:00〜土曜 02:00 など）とタイムゾーンに対応（デフォルトは `Asia/Shanghai`、`DBOLLO_TZ` で変更可能） |
| 変更凍結 | オーナーは自分のアプリを凍結でき（環境の限定も可）、管理者は全体凍結を設定できます。凍結中は予約公開も実行されません |
| 緊急公開 | ウィンドウ外やアプリの凍結中でも、オーナーは理由を記入すれば公開できます。全体凍結中に緊急公開できるのは管理者だけです。理由は公開メモと監査ログに残ります |
| グレー中の全体公開 | グレー進行中に全体公開やロールバックをするとき、「グレーを終了」（全インスタンスに新しい内容）か「グレーを維持」（グレー対象はグレー版のまま）を選びます |

コンソール左側の「リリース管理」ページにすべての凍結と予約公開がまとまっています。リリースウィンドウは「アプリ設定 → リリース管理」で設定します。

## クライアント SDK

| SDK | 実行環境 | インストール | 特長 | ドキュメント |
| --- | --- | --- | --- | --- |
| Go | Go 1.26+ | `go get` | 変更コールバック、ローカルキャッシュ、再接続待ちの上限設定 | 下記 |
| Java | Java 17+ | Maven Central：`io.github.chenfyuan.dbollo:dbollo-client` | 依存なし。SSE が通らなければロングポーリングへ自動切り替え | [sdk/java](sdk/java/README.md) |
| Spring Boot | Spring Boot 3 / 4 | Maven Central：`io.github.chenfyuan.dbollo:dbollo-spring-boot-starter` | `@Value` と `@ConfigurationProperties` のホットリロード | [sdk/java](sdk/java/README.md#spring-boot) |
| Python | Python 3.10+ | `pip install dbollo` | 同期 + asyncio、YAML / JSON の展開 | [sdk/python](sdk/python/README.md) |
| Node.js | Node.js 20+ | `npm install dbollo` | TypeScript、ESM + CommonJS、`for await` | [sdk/node](sdk/node/README.md) |

すべての SDK が SSE プッシュ、変更コールバック、グレーラベル、アクセストークン、ローカルキャッシュによるフォールバックに対応しています。各 SDK の README は中国語です。

**新しく作成したアプリは、デフォルトでクライアントにトークンを要求します。** コンソールの「アプリ設定 → アクセストークン」で client スコープのトークンを作成し、環境変数 `DBOLLO_TOKEN` で SDK に渡してください。トークンのないリクエストは 401 になります。既存アプリの設定はアップグレード後も変わりません。3 つのモード（enforce / warn / off）と既存アプリの移行手順は[クライアント認証ガイド（英語）](docs/CLIENT-AUTH.en.md)を参照してください。

### Go

```bash
go get github.com/Chenfyuan/dbollo/server/sdk/dbollo
```

```go
client, err := dbollo.New(dbollo.Options{
    Server:     "http://dbollo.internal:8080",
    App:        "order-service",
    Env:        "PRO",
    Namespaces: []string{"application", "risk-rules"},
    Token:      os.Getenv("DBOLLO_TOKEN"), // 機密設定を読むとき、またはアプリがクライアント認証を必須にしているとき
    Labels:     []string{"canary"},         // 任意。ラベルによるグレーリリースに参加
    CacheDir:   "/var/cache/dbollo",        // サーバーに届かないときに使うローカルキャッシュ
    MaxBackoff: 30 * time.Second,           // 再接続待ちの上限（デフォルト 30 秒）。接続できたらリセット
    IdleTimeout: 70 * time.Second,          // イベントストリームがこの時間無音なら再接続（デフォルト 70 秒、サーバーは 20 秒ごとにハートビート）。フリーズしたレプリカに捕まらないため
    RefreshInterval: 5 * time.Minute,       // 定期的な取り直し（デフォルト 5 分、負の値で無効）。通知を取りこぼしても追いつく
})
if err != nil {
    log.Fatal(err)
}
defer client.Close()

port := client.Get("application", "server.port")
rules := client.Content("risk-rules") // json / yaml / text ネームスペースは原文を取得

client.OnChange(func(e dbollo.ChangeEvent) {
    log.Printf("ネームスペース %s が v%d に更新: %v", e.Namespace, e.Version, e.Changes)
})
```

### Java

純粋な Java クライアントでサードパーティ依存はありません。

```xml
<dependency>
  <groupId>io.github.chenfyuan.dbollo</groupId>
  <artifactId>dbollo-client</artifactId>
  <version>1.4.0</version>
</dependency>
```

```java
DbolloClient client = DbolloClient.start(DbolloOptions.builder()
        .server("http://dbollo.internal:8080")
        .app("order-service")
        .env("PRO")
        .namespaces("application", "risk-rules")
        .token(System.getenv("DBOLLO_TOKEN"))
        .cacheDir(Path.of("/var/cache/dbollo"))
        .build());

int poolSize = client.getInt("application", "pool.size", 10);
String rules = client.getContent("risk-rules");
client.addChangeListener(e -> log.info("{} が v{} に更新: {}", e.namespace(), e.version(), e.changedKeys()));
```

### Spring Boot

`dbollo-spring-boot-starter` を追加し、数行設定するだけです。

```yaml
spring.application.name: order-service
dbollo:
  server: http://dbollo.internal:8080
  env: PRO
  namespaces: application, risk-rules   # YAML / JSON ネームスペースは risk.limits.qps のようなキーに展開される
  token: ${DBOLLO_TOKEN:}
```

`@Value("${payment.timeout}")` のフィールドと setter、JavaBean 形式の `@ConfigurationProperties` は公開後に自動で更新され、業務側で受け取れる `DbolloConfigChangedEvent` が発行されます。コンストラクタで注入された値は起動時に一度だけ設定され、ホットリロードされません。

### Python

サードパーティ依存なし（PyYAML は任意）で、同期クライアントと asyncio クライアントの両方があります。

```python
from dbollo import DbolloClient

client = DbolloClient.start(
    server="http://dbollo.internal:8080",
    app="order-service",
    env="PRO",
    namespaces=["application", "risk-rules"],
    token=os.environ.get("DBOLLO_TOKEN"),
    cache_dir="/var/cache/dbollo",
)

pool_size = client.get_int("application", "pool.size", 10)
limits = client.flatten("risk-rules")       # YAML / JSON を {"limits.qps": "100"} に展開

@client.on_change("application")
def on_change(e):
    log.info("%s が v%d に更新: %s", e.namespace, e.version, e.changed_keys)
```

### Node.js

TypeScript で書かれ、ランタイム依存なし（組み込みの `fetch` を使用）。ESM と CommonJS の両方を提供します。

```ts
import { DbolloClient } from 'dbollo';

const client = await DbolloClient.start({
  server: 'http://dbollo.internal:8080',
  app: 'order-service',
  env: 'PRO',
  namespaces: ['application', 'risk-rules'],
  token: process.env.DBOLLO_TOKEN,
  cacheDir: '/var/cache/dbollo',
});

const poolSize = client.getInt('application', 'pool.size', 10);
client.onChange((e) => console.log(`${e.namespace} が v${e.version} に更新`, e.changedKeys));
for await (const e of client.changes('risk-rules')) reloadRules(client.getDocument('risk-rules'));
```

### HTTP（任意の言語）

```bash
# 設定を JSON で取得。If-None-Match に対応
curl -s http://localhost:8080/v1/configs/order-service/PRO/default/application

# 原文を取得：properties / json / yaml / text
curl -s http://localhost:8080/v1/configs/order-service/PRO/default/application/raw

# SSE で購読（推奨）。ns は「名前:既知のリリース ID」、複数はカンマ区切り
curl -N "http://localhost:8080/v1/watch?app=order-service&env=PRO&ns=application:0"

# ロングポーリングで購読
curl -s "http://localhost:8080/v1/notifications?app=order-service&env=PRO&ns=application:0&timeout=60"
```

クライアントはクエリパラメーター `instance`（インスタンス ID）、`ip`、`labels` でグレーリリースに参加します。トークンは `Authorization: Bearer dbk_...` または `?token=` で渡します。

公開ネームスペースを関連付けている場合、返される `configurations` はすでにマージ済みです。`releaseId` は公開側と自アプリ側のバージョンから計算した複合 ID で、どちらかが公開すると変わります。さらに各層のバージョンを示す `layers` フィールドが付きます。`releaseId` の変化だけを見ているクライアントは変更不要です。

### Open API（CI / スクリプト）

「アプリ設定 → アクセストークン」で「Open API 読み書きと公開」の権限を持つトークンを作成します。

```bash
TOKEN=dbk_xxx
BASE=http://localhost:8080/api/apps/order-service/envs/FAT/clusters/default/namespaces/application

curl -X PUT  -H "Authorization: Bearer $TOKEN" -d '{"value":"200"}' $BASE/items/pool.size
curl -X POST -H "Authorization: Bearer $TOKEN" -d '{"title":"CI による公開"}' $BASE/publish
```

API の一覧は[設計ドキュメント · API 一覧](docs/DESIGN.md#9-接口一览)（中国語）を参照してください。

### Webhook

公開、グレーリリース、ロールバックの後、Dbollo は設定された URL に JSON を POST します。予約公開が実行されなかった場合（凍結やウィンドウで止められた、内容が古くなった）は `release.schedule-failed` / `release.schedule-stale` を送ります。

> Webhook はデフォルトでパブリックアドレスにだけ送れます。自ホスト、内部ネットワーク、クラウドのメタデータアドレスは拒否され（作成時と毎回の接続時に確認）、リダイレクトにも従いません。受信先が内部にある場合は、サーバー管理者が `DBOLLO_WEBHOOK_ALLOW` でその範囲を許可します。

| ヘッダー | 説明 |
| --- | --- |
| `X-Dbollo-Event` | イベント名。ボディの `event` と同じ（例：`release.publish`） |
| `X-Dbollo-Delivery` | この通知の一意な ID。リトライでも変わらないので、受信側の重複排除に使う |
| `X-Dbollo-Signature` | シークレット設定時の `sha256=<hex>`。`HMAC-SHA256(secret, body)` で計算 |

通知は変更と同じデータベーストランザクションで `webhook_deliveries` テーブルに書き込まれ、コミット後にいずれかのレプリカが配信します。変更を行ったレプリカが配信前にクラッシュしても、60 秒のリースが切れれば別のレプリカが引き継ぐので失われません。受信側が 2xx 以外を返すかタイムアウトすると、1 秒、5 秒、30 秒、2 分、10 分、30 分の間隔でリトライし、計 7 回（約 43 分）で失敗とします。配信は**少なくとも 1 回**なので `X-Dbollo-Delivery` で重複を排除してください。通知の到着順は保証されないため、ボディの `releaseId` を基準にしてください。

「アプリ設定 → Webhook」の下にある配信記録（アプリのオーナーが閲覧可能）には、各配信の状態、試行回数、失敗理由、次回リトライ時刻が表示され、状態・URL・イベントで絞り込めます。行を開くと送信した内容全体を確認できます。失敗またはキャンセルされた配信は手動でリトライでき、同じ `X-Dbollo-Delivery` が使われます。完了した記録は 7 日間保持されます。API：`GET /api/apps/{app}/webhook-deliveries`、`POST /api/apps/{app}/webhook-deliveries/{id}/retry`。

### AI アシスタント（MCP）

`dbollo mcp` は読み取り専用の [MCP](https://modelcontextprotocol.io) サーバーです。Claude Desktop、Claude Code、Cursor、VS Code などの AI アシスタントから、アプリ、環境、ネームスペース、設定、公開履歴、変更履歴を参照できます。編集・公開・承認のツールは一切ありません。あなた自身の Open API トークンまたはユーザーで読み取るので Dbollo の権限チェックがそのまま適用され、機密値は常にマスクされます。stdio と Streamable HTTP に対応しています：

```bash
claude mcp add dbollo -e DBOLLO_SERVER=http://localhost:8080 -e DBOLLO_TOKEN=dbk_xxx -- dbollo mcp
```

Claude Desktop、Cursor、VS Code の設定、ツール一覧、マスクのルールは [MCP ガイド](docs/MCP.en.md)（英語）を参照してください。

## 設定パラメーター

| コマンドライン引数 | 環境変数 | デフォルト | 説明 |
| --- | --- | --- | --- |
| `-addr` | `DBOLLO_ADDR` | `:8080` | 待ち受けアドレス |
| `-data` | `DBOLLO_DATA` | `./data` | `dbollo.db` と `master.key` を置くデータディレクトリ（SQLite 使用時） |
| `-db` | `DBOLLO_DB` | 空（SQLite） | データベースの URL。空ならデータディレクトリの SQLite。`mysql://ユーザー:パスワード@ホスト:3306/DB名` または `postgres://ユーザー:パスワード@ホスト:5432/DB名` で複数レプリカモード |
| `-master-key-file` | `DBOLLO_MASTER_KEY_FILE` | | マスターキー（16 進 64 文字）をファイルから読む。Kubernetes Secret のマウント向け |
| `-kms` | `DBOLLO_KMS` | | マスターキーを Vault または AWS KMS に置く：`vault-transit://KEY`、`vault-kv://PATH`、`awskms://KEY-ID または alias/NAME?region=R`。[鍵管理](docs/KEYS.en.md)を参照 |
| `-previous-kms` | `DBOLLO_PREVIOUS_KMS` | | 以前のマスターキー。移行やリカバリーのときのアンラップにだけ使う |
| `-recovery-public-key` | `DBOLLO_RECOVERY_PUBLIC_KEY` | | すべてのデータキーをラップする RSA 公開鍵ファイル。オフラインのリカバリー用（`dbollo keys gen-recovery-key`） |
| `-node-id` | `DBOLLO_NODE_ID` | ホスト名 + ランダムな接尾辞 | `/api/cluster` と `/readyz` に表示されるレプリカ名 |
| `-advertise` | `DBOLLO_ADVERTISE` | | このレプリカの外部アドレス（表示専用） |
| `-client-auth-default` | `DBOLLO_CLIENT_AUTH_DEFAULT` | `enforce` | モードを指定せずに作成したアプリのクライアント認証モード：`enforce`（トークン必須）、`warn`（トークンなしでも取得できるがコンソールで警告表示）、`off`。[ガイド](docs/CLIENT-AUTH.en.md) |
| `-client-auth-min` | `DBOLLO_CLIENT_AUTH_MIN` | `off` | すべてのアプリに適用する最低モード。`warn` で全アプリのトークンなしクライアントを洗い出し、`enforce` で全体を強制 |
| `-shutdown-delay` | `DBOLLO_SHUTDOWN_DELAY` | `0` | SIGTERM を受けたら `/readyz` を 503 にして新しい購読を断り、この時間だけ処理を続けてから購読を閉じて終了する。ロードバランサーが先にこのレプリカを外せるようにするため。Kubernetes マニフェストでは `5s` |
| `-auth-config` | `DBOLLO_AUTH_CONFIG` | | シングルサインオン（OIDC / OAuth2、CAS、LDAP）の YAML 設定ファイル。秘密情報は `${環境変数}` と書ける。[docs/SSO.en.md](docs/SSO.en.md)（英語）を参照 |
| `-trusted-origins` | `DBOLLO_TRUSTED_ORIGINS` | なし | リクエスト自身の `Host` とシングルサインオンの `publicUrl` のほかに、ブラウザからの書き込みを許すオリジン（`https://dbollo.example.com` など、カンマ区切り）。リバースプロキシが `Host` を書き換え、ブラウザが `Sec-Fetch-Site` を送らない場合だけ必要です |
| `-trusted-proxies` | `DBOLLO_TRUSTED_PROXIES` | `127.0.0.0/8,::1/128` | ロードバランサー / リバースプロキシのアドレスまたは CIDR（カンマ区切り）。ここからのリクエストだけが `X-Forwarded-For` / `X-Real-IP` を設定でき、右から読んで最初のリストにないアドレスを使います。`none` はどのプロキシも信頼しません。ログイン制限はこのアドレスで数えるので、プロキシの後ろでは必ず設定してください |
| `-webhook-allow` | `DBOLLO_WEBHOOK_ALLOW` | 空 | Webhook はデフォルトでパブリックアドレスにだけ送れます。自ホスト、内部ネットワーク、リンクローカル（クラウドのメタデータ `169.254.169.254` を含む）は拒否されます。内部の受信先はここにアドレスか範囲を列挙します（例 `10.20.0.0/16`）。`private` はすべての内部範囲を許可 |
| `-prometheus-url` | `DBOLLO_PROMETHEUS_URL` | 空 | メトリクスゲートの既定ソース（`default`）となる Prometheus の URL。[docs/GATES.en.md](docs/GATES.en.md)（英語）参照 |
| `-metric-sources` | `DBOLLO_METRIC_SOURCES` | 空 | 複数のソースや認証が必要なソースを定義する YAML ファイル。コンソールではここで定義したソースしか選べず、アドレスは入力できません |
| `-db-wait` | `DBOLLO_DB_WAIT` | `0` | 起動時にデータベースへつながらなければバックオフ付きで再試行し、最大この時間待って終了します。`0` は待ち続けます。その間 `/livez` は 200、`/readyz` は 503 |
| `-demo` | | `false` | 空のデータベースにデモデータを投入 |
| `-version` | | | バージョンを表示 |
| | `DBOLLO_ADMIN_PASSWORD` | ワンタイム（ログに出力） | 初回起動時に作成される admin のパスワード。未設定ならワンタイムパスワードをログに出力し、初回ログインで変更が必要（`-demo` は `admin123`） |
| | `DBOLLO_LOGIN_MAX_FAILURES` | `5` | アカウントをロックするまでの連続失敗回数。`0` でロックしない |
| | `DBOLLO_LOGIN_LOCK_MINUTES` | `15` | ロックの長さ（分） |
| | `DBOLLO_MASTER_KEY` | 自動生成 | 機密設定のマスターキー（16 進 64 文字）。設定すると `master.key` は読まない。MySQL / PostgreSQL では `-kms` がない限り必須（または `-master-key-file`）。全レプリカで同一にする必要があり、データキーをアンラップできないレプリカは起動を拒否する |
| | `DBOLLO_KEY_REFRESH` | `10s` | レプリカがデータキーを読み直す間隔。ローテーションはこの時間内に反映される |
| | `DBOLLO_EVENT_POLL` | `100ms` | 複数レプリカモードで他レプリカの変更イベントを読む間隔。レプリカ間プッシュ遅延の上限を決める |
| | `DBOLLO_WEBHOOK_POLL` | `1s` | 他レプリカが残した、またはリトライ待ちの Webhook を確認する間隔。自レプリカの通知はコミット直後に送信 |
| | `DBOLLO_TZ` | `Asia/Shanghai` | 新しいリリースウィンドウのデフォルトのタイムゾーン（ウィンドウごとに設定も可能） |

> ⚠️ 本番環境では管理者パスワードを安全に保管し、`master.key` をバックアップしてください（または `DBOLLO_MASTER_KEY`、`-kms` で Vault / AWS KMS を使用）。マスターキーを失い、リカバリーキーもない場合、暗号化された機密設定は復号できません。ローテーション、Vault / KMS への移行、1.2 からのアップグレード、リカバリーは[鍵管理](docs/KEYS.en.md)を参照してください。

## 運用

- **プローブ**：`GET /livez` はプロセスが応答するかだけを見ます（Kubernetes の liveness 用）。`GET /readyz` はレプリカの起動中（データベース待ち）と停止処理中だけ 503 です（readiness とロードバランサー用）。データベースが落ちても両方 200 のままで、レプリカはメモリ上の設定で応答を続け、本文の `db` は `down`、`dbollo_db_up` は 0 になります。このメトリクスでアラートを出してください。`/healthz` は既存のロードバランサー設定向けに `/readyz` と同じ動きをし、データベース停止で 503 を返したりエラー内容を返したりしなくなりました。
- **メトリクス**：`GET /metrics`（Prometheus 形式）。リクエスト数、設定取得数、304 の回数、公開回数、プッシュイベント数、現在の購読接続数、Webhook の成功 / 失敗 / 配信待ち数。複数レプリカ時は `dbollo_leader` と `dbollo_cluster_events_received_total` も出ます。Go ランタイム指標：`go_goroutines`、`go_memstats_heap_inuse_bytes`、`go_memstats_sys_bytes`、`go_gc_cycles_total`、`go_gc_pause_seconds_total`、`go_gc_pause_max_recent_seconds`。
- **クラスターの状態**：`GET /api/cluster`（管理者）で、レプリカ一覧、生存状態、現在のリーダー、購読接続数を確認できます。
- **バックアップ**：SQLite はサーバーを止めてデータディレクトリをコピーするか、稼働中に `sqlite3 dbollo.db ".backup backup.db"` を実行します。MySQL / PostgreSQL はそれぞれのツールでバックアップし、マスターキーも保管してください。`dbollo export` / `dbollo import` でアプリ単位のエクスポートとインポートもできます。手順と復旧訓練は[ガイド](docs/BACKUP.en.md)を参照してください。
- **ローリングアップグレード**：複数レプリカモードではレプリカを 1 つずつ再起動します。マイグレーションは起動時にデータベースのロックを取って実行されるので、同時に起動しても 1 回だけです。
- **グレースフルシャットダウン**：`SIGINT` / `SIGTERM` を受けるとプッシュ接続をすべて閉じ、クライアントは自動で再接続します。
- **リバースプロキシ**：SSE にはバッファリングの無効化が必要です。Nginx なら `/v1/watch` に `proxy_buffering off;` と十分長い `proxy_read_timeout` を設定します。
- **アカウントの復旧**：`dbollo reset-password -user 名前 [-data ディレクトリ | -db URL] [-password-stdin]` でデータベースに直接パスワードを設定します。

### 1.3 からのアップグレード

1.4.0 ではセキュリティチェックで見つかった高リスク 3 件と中リスク 6 件を修正しました。次の点で設定変更が必要になる場合があります：

1. **OIDC・OAuth2・CAS でログインする場合、`publicUrl` が必須です。** 未設定だとサーバーは起動しません。ブラウザで開くコンソールのアドレスを、全レプリカで同じ値にして設定してください（[シングルサインオン](docs/SSO.en.md)）。LDAP のみの場合は影響ありません。
2. **クライアントは client トークンだけを使えます。** Open API トークンやアラート用トークンで設定を取得しているプログラムは、強制モードでは 401、それ以外ではシークレット値を受け取れません。client トークンに切り替えてください。
3. **API でシークレットを同期するには、同期元環境の編集権限が必要です。** コンソールの同期はもともとシークレットを選べないため影響ありません。
4. **シングルサインオンを複数設定している場合、アカウントは作成元のログイン方式からしかログインできません。** 別のログイン方式の同名ユーザーは拒否されます。同じ人だと確認できる場合は、そのログイン方式に `linkProviders` を設定してください（[シングルサインオン](docs/SSO.en.md#same-names-in-several-providers)）。
5. **グループのルールは完全な名前で照合します。** ID システムが DN やパスでグループを送る場合（AD の `memberOf`、Full group path を有効にした Keycloak）、`adminGroups`・`allowedGroups`・`roles` に短い名前だけを書いたルールは一致しなくなり、管理者は次回ログイン時に管理者でなくなります。完全な DN やパスに書き換えてください。管理者しかグループを作れない ID システムでは、`shortGroupNames: true` で従来の動作を保てます。
6. **OIDC で `email` をユーザー名にする場合、ID システムがメールアドレスを確認済みである必要があります**（`email_verified` が `true`）。この claim を送らない場合は `allowUnverifiedEmail: true` を設定してください。
7. **ログインセッションで API を呼ぶスクリプトは `Content-Type: application/json` を付けてください。** Cookie 付きの書き込みが JSON でないと 415 になります。Open API トークンを使うスクリプトは影響ありません。別サイト（同じドメインの別サブドメインを含む）からのブラウザの書き込みは 403 になります。リバースプロキシが `Host` を書き換える場合は、コンソールのアドレスを `DBOLLO_TRUSTED_ORIGINS` に追加してください（`publicUrl` を設定していれば自動的に信頼されます）。

### 1.2 からのアップグレード

1.3 では次の 3 点で、アップグレード時に設定が必要になることがあります。

1. **Kubernetes のプローブ。** readiness は `/readyz`、liveness は `/livez` に向けてください（`deploy/kubernetes` のマニフェストは変更済み）。`/healthz` は残り `/readyz` と同じ動きになるため、データベースが落ちても失敗しなくなりました。データベース障害の検知に使っていた場合は、新しいメトリクス `dbollo_db_up` でアラートしてください。
2. **ロードバランサーやリバースプロキシの後ろでは `DBOLLO_TRUSTED_PROXIES` を設定します。** 既定ではこのホストからの `X-Forwarded-For` だけを信頼します。設定しないと全ユーザーがログイン制限でプロキシのアドレスを共有し、30 回の誤入力でそのプロキシ経由のログインが 15 分間制限されます。信頼されていない転送ヘッダーを送ったアドレスはサーバーログに出ます。
3. **内部アドレスへの Webhook は許可が必要です。** Webhook は既定で公開アドレスにしか送れません。内部やローカルを指す既存の Webhook はアップグレード後に失敗し、配信記録にブロックされたと出ます。受信側のレンジを `DBOLLO_WEBHOOK_ALLOW` で許可してください。

### 1.1 からのアップグレード

1.2 でアカウント管理と環境ごとの権限が加わり、起動時にデータベースが移行されます。すでに使っているチームは次の 3 点に注意してください。

1. **編集者は保護環境を変更できなくなります。** PRO（および保護環境に指定した環境）では、アプリの編集者は閲覧のみです。アップグレードの前後に、オーナーが必要な人に PRO の編集権限を付与するか（アプリ設定 → メンバーと権限 → 調整）、管理者がその環境の保護を外してください。オーナーと Open API 読み書きトークンは影響を受けません。
2. **`admin123` は使えなくなります。** `admin` がまだ旧既定パスワードのままなら、次回ログイン時に新しいパスワードの設定を求められ、それまでほかの操作はできません。パスワードの規則でも `admin123` などのよくあるパスワードは拒否されます。
3. **ローリングアップグレード中は新旧が混在します。** 1.1 のままのレプリカは環境ごとの付与を知らないので、すべて更新してからこの制限に頼ってください。

1 つの環境に限定したトークンは、検索・監査ログ・承認申請・予約リリース・凍結でもその環境しか見えなくなりました。

## パフォーマンス

より詳しく再現可能なベンチマークは **[ベンチマークレポート（英語）](docs/BENCHMARK.en.md)**（[中国語版](docs/BENCHMARK.md)）にあります。独立プロセス、最大 15,000 の SSE 接続、素の `net/http` との比較、CPU プロファイルを含み、スクリプトは [`bench/`](bench/) にあります。Dbollo を 2 CPU コアに制限した状態で、1 回の公開が 10,000 購読者に届くまでの p99 は 83–113 ms、1 接続あたり約 40 KB、10,000 のアイドル接続で 0.01–0.02 コア、GC の最長停止は 3 ms 未満でした。

下の表は以前のプロセス内テスト（`make load`）です。

4 コアのクラウド VM 1 台で、サーバー、データベース、負荷生成ツールを同居させて計測しました（`make load`、`make load-cluster`）。2,000 の SSE 購読接続に対して 1 回公開し、全購読者にプッシュが届くまでの時間（公開 API 自体の時間を含む）を計測。取得は並行数 32 です。

| 構成 | プッシュ p50 | プッシュ p99 | 設定取得 | 304 応答 |
| --- | --- | --- | --- | --- |
| SQLite シングルノード | 16.8 ms | 22.3 ms | 約 50,000 回/秒 | 約 61,000 回/秒 |
| PostgreSQL 17、1 レプリカ | 40.4 ms | 46.3 ms | 約 46,000 回/秒 | 約 59,000 回/秒 |
| PostgreSQL 17、3 レプリカ | 45.5 ms | 86.6 ms | 約 54,000 回/秒 | 約 64,000 回/秒 |
| MySQL 8.4、1 レプリカ | 31.6 ms | 37.2 ms | 約 50,000 回/秒 | 約 60,000 回/秒 |
| MySQL 8.4、3 レプリカ | 54.4 ms | 117.5 ms | 約 53,000 回/秒 | 約 60,000 回/秒 |

- 3 レプリカでは購読者が均等に分散します。公開は 1 つのレプリカで処理され、残り 2 つは次のイベントポーリング（デフォルト 100 ms ごと）で変更を受け取ります。レプリカ間で購読者が起こされるまでの実測は約 30 ms です。
- 3 つのレプリカとデータベースが同じ 4 コアのマシン、同じプロセスで動いたため、取得のスループットはレプリカ数に比例して増えていません。実際の配置では取得は各レプリカのメモリキャッシュから返るので、スループットはおおむねレプリカ数に比例して伸びるはずです。
- 購読者 1 人へのプッシュ遅延は約 1 ms です。
- フェイルオーバー（3 プロセス + ロードバランサーの自動テスト）：Go SDK の接続先レプリカを強制終了すると、SDK は約 1 秒で別のレプリカに再接続して次の公開を受け取りました。リーダーを強制終了すると、10 秒のリース内に別のレプリカが引き継ぎました。

参考として、Apollo はデフォルトで 1 秒ごとにデータベースをスキャンして新しい公開を検出します。上記の数値は桁感を示すもので、実際の結果はハードウェアとネットワークに左右されます。より大きな規模は[ベンチマークレポート](docs/BENCHMARK.en.md)を参照してください。

## Dbollo と Apollo の比較

| 項目 | Dbollo | Apollo |
| --- | --- | --- |
| デプロイ | 😄 1 つのバイナリで全環境を管理。SQLite を内蔵しており MySQL なしで動く | 😢 環境ごとに Config / Admin Service、さらに Portal、Meta Server、Eureka。4 環境で最低 5 つのデータベースが必要 |
| プッシュ | 😄 プロセス内イベント + SSE。単一の購読者へ約 1 ms、レプリカ間は約 30 ms | 😢 デフォルトで毎秒データベースをスキャンするため最大約 1 秒遅れ、全 Config Service がデータベースをポーリングし続ける |
| グレーリリース | 😄 割合（安定したバケット）、IP / CIDR、インスタンスラベル | 😢 IP、ラベル、AppId の完全一致のみ。割合指定はできない |
| 公開前の検証 | 😄 構文 + JSON Schema（型、範囲、必須キー）。不正な設定は公開できない | 😢 形式が解析できるかだけを確認。型や範囲が間違っていても公開できる |
| 機密設定 | 😄 AES-256-GCM で暗号化保存、コンソールでマスク、閲覧はすべて監査記録 | 😢 平文で保存し平文で表示 |
| ロールバック | 😄 任意の過去バージョンへ。下書きも同時に復元できる | 😢 UI では直前のバージョンにしか戻せない |
| 承認 | 😄 変更申請、自己承認の禁止、下書き変更で申請が自動失効、完全な監査記録 | 😢 リリースレビューのみ。申請や失効の仕組みはない |
| コンソール | 😄 React 18 + TypeScript + shadcn/ui、ライト / ダークテーマ | 😢 AngularJS 1.x |

この表には、両方にあって Dbollo のほうが優れている機能だけを載せています。Apollo には長年の大規模な本番実績と大きなコミュニティがあり、公式の .NET クライアントとより多くのコミュニティ SDK があります。シングルサインオンと環境間の設定同期は両方にあります。これらの点では Apollo のほうが成熟しているか、Dbollo と同等です。Apollo の詳しい分析は[設計ドキュメント](docs/DESIGN.md#1-apollo-分析)（中国語）にあります。

## Apollo からの移行

`dbollo import-apollo` を使うと、Apollo のアプリ、環境、クラスター、ネームスペース（公開ネームスペースと関連付けを含む）と**公開済み**の設定を、コマンド 1 つで Dbollo にインポートできます。インポート前にプレビューでき、何度でも実行できます。再実行すると、前回以降に Apollo で変わった分だけが反映されます。

### 設定のインポート

Apollo の読み取り方法は 3 つあり、どれか 1 つを選びます。

| 方法 | オプション | 向いている場面 |
| --- | --- | --- |
| ConfigDB を直接読む | `--apollo-db 環境=DSN`（環境ごとに 1 つ） | Apollo のデータベースに接続できるなら最適です。読み取り専用アカウントで十分で、公開ネームスペースの所有アプリも正確にわかります |
| Open API | `--apollo-portal URL --apollo-token TOKEN` | データベースの権限がもらえないとき。トークンは Apollo の「開放平台授権管理」で作成し、インポートするアプリに権限を付けます |
| スナップショットファイル | `--snapshot FILE` | Apollo と Dbollo のネットワークがつながっていないとき。Apollo に届くマシンで `--export FILE` で書き出し、ファイルを持ち込んでからインポートします |

```bash
export DBOLLO_PASSWORD=...   # Dbollo ユーザーのパスワード。既定のユーザーは admin（--user で変更）

# 1. プレビュー：比較のみで書き込まない
dbollo import-apollo \
  --apollo-db DEV=mysql://reader:***@10.0.0.5:3306/ApolloConfigDB \
  --apollo-db PRO=mysql://reader:***@10.0.1.5:3306/ApolloConfigDB \
  --server http://dbollo.internal:8080 --dry-run

# 2. 問題なければ --dry-run を外して実行。その後もいつでも再実行して差分を反映できます
```

出力には作成するアプリ、クラスター、ネームスペース、関連付けと、ネームスペースインスタンスごとの結果（公開予定、公開済み、承認待ち、変更なし、スキップ、失敗）が、追加・変更・削除された key とともに表示されます。失敗があると終了コードは 1 になり、`--report FILE` で JSON のレポートも保存できます。

対応関係：

| Apollo | Dbollo |
| --- | --- |
| AppId | アプリ ID。既定で小文字に変換します（`SampleApp` → `sampleapp`）。`--app-map SampleApp=sample-app` で名前を変えられます |
| 環境 | 同名の環境。`--env-map PROD=PRO` で対応付けます。Dbollo にない環境はエラーになり、`--create-envs` を付けると自動で作成します |
| クラスター | 同名のクラスター。足りないものは自動で作成します |
| 非公開ネームスペース | 同名のネームスペース。拡張子は残します（例：`datasource.json`）。properties、json、yaml / yml は形式そのまま、xml と txt はテキストとして保存します |
| 公開ネームスペースと関連付け | 公開ネームスペースと関連付けによる上書き。Apollo の関連付け側の公開が Dbollo の上書き層になります |
| 最新の有効な公開 | 下書きに書き込んで新しいバージョンとして公開し、バージョンのコメントに Apollo の公開名と時刻を残します |
| 設定項目のコメント | 設定項目のコメント |

よく使うオプション：`--apps` と `--envs` で一部だけインポートします。`--no-publish` は下書きだけ書き込み、公開しません。`--secret-keys default` はパスワードやトークンのような key を機密設定にします。機密設定はトークンを持つクライアントしか読めないので、先にアプリのトークンを用意してください。すべてのオプションは `dbollo import-apollo -h` で確認できます。

インポートを安全にする仕組み：

- Dbollo の管理 API 経由で書き込むため、コンソールでの操作と同じく権限、検証、監査ログ、プッシュ、Webhook がすべて働きます。単一ノードでも複数レプリカでも同じです。
- ネームスペースごとに下書きを丸ごと置き換えてから公開します。Dbollo の現在のバージョンと同じなら新しいバージョンは作らないので、再実行してもバージョンは増えません。
- Dbollo 側に未公開の編集があるネームスペースはスキップします。破棄してよいと確認できたら `--overwrite-drafts` を付けます。
- 公開承認が必要なネームスペースでは公開申請を出します。リリースウィンドウや変更凍結で止められたものは失敗として報告し、下書きは書き込まれた状態になります。
- Apollo には参照だけで、変更はしません。スナップショットファイルには平文の設定が入るため、権限 0600 で書き出します。使い終わったら削除してください。

### インポートされないもの・違いが出るところ

- グレーブランチと未公開の編集：最新の有効な公開だけをインポートし、どちらの場合もレポートで知らせます。
- ユーザー、権限、Open API トークン、公開履歴。
- Dbollo が保存できない key（英字、数字、`_ . - : [ ] / @` のみ使えます）：既定ではそのネームスペースを失敗にします。`--skip-invalid-keys` を付けるとその key だけを飛ばします。
- Apollo では関連付け側で公開した JSON / YAML が公開層を丸ごと置き換えますが、Dbollo は 2 つを深くマージするため、公開層にしかないフィールドが残ります。レポートで確認を促します。
- Apollo の関連付けは環境とクラスターごとに効きますが、Dbollo の関連付けはアプリ単位なので、すべての環境に公開設定が届きます。
- Apollo 2.5 より前の Open API では、公開ネームスペースの所有アプリが読めません。1 つのアプリにしかなければそのアプリが所有者とみなし、警告を出します。複数のアプリにあるときは `--public-owner TEST1.redis=InfraCommon` で指定するか、`--apollo-db` を使ってください。

### 実際の Apollo での検証

[`deploy/apollo-e2e/run.sh`](deploy/apollo-e2e/) は Docker で DEV と PRO の 2 環境を持つ Apollo 2.4.0 を起動し、4 つのアプリ、6 種類の形式、上書き付きの公開ネームスペース、追加のクラスター、グレーブランチ、未公開の編集を用意します。そのうえで Open API と ConfigDB の両方から新しい Dbollo 2 台にインポートし、クライアントが両方から受け取る設定を比べます。35 個のネームスペースインスタンスのうち 33 個は完全に一致し、残り 2 個は上で挙げた想定どおりの違い（スキップした key と、YAML の関連付けの深いマージ）です。2 回目のインポートでは何も変わりません。検証したのは Apollo 2.4.0 だけです。ConfigDB の読み取りで使うテーブルと列は Apollo 1.x にもありますが、検証はしていません。

### クライアントの切り替え

Apollo のクライアントはクライアント API が異なるため Dbollo に直接接続できません。Dbollo SDK に切り替えます。

| Apollo | Dbollo |
| --- | --- |
| Portal / Open API トークン | コンソール / 「Open API 読み書きと公開」トークン |
| Java クライアント、`@Value` のホットリロード | Java SDK、Spring Boot Starter |
| `@ApolloConfigChangeListener` | `addChangeListener` / `DbolloConfigChangedEvent` |
| グレールール | グレーリリース（割合も指定可能） |
| 公開レビュー | 公開承認 |

1. `import-apollo` で設定をインポートし、コンソールで確認します。
2. 各アプリのクライアント依存を Dbollo SDK に切り替え、テスト環境でグレーリリースを使って確認してから、環境ごとに移行します。
3. 切り替え中は Apollo を正とし、Apollo で変更したらインポートを再実行して反映します。すべてのアプリが移行したら、Apollo での変更をやめます。

## テスト

```bash
make test           # go vet + レースディテクター付きの全 Go テスト + コンソールの型チェックと単体テスト
make test-postgres  # PostgreSQL で全 Go テスト。クラスターとフェイルオーバーを含む（DB_POSTGRES で接続先を指定）
make test-mysql     # MySQL で全 Go テスト（DB_MYSQL で接続先を指定）
make test-java      # Java SDK の単体テスト + 実サーバーとの結合テスト（JDK 17+、Maven）
make test-python    # Python SDK のテスト（Python 3.10+。先に pip install -e "sdk/python[test]"）
make test-node      # Node.js SDK のテスト（Node.js 20+）
make load           # ローカルの負荷テスト
make load-cluster   # 3 レプリカの負荷テスト。DBOLLO_TEST_DB を設定
make bench          # 完全なベンチマーク（docs/BENCHMARK.en.md）。独立プロセス、PostgreSQL / MySQL は Docker
```

`main` への push ごとに GitHub Actions が 10 個のジョブを実行します。サーバーとコンソール、MySQL 8.4 と PostgreSQL 17 それぞれでの全 Go テスト（クラスターと 3 プロセスのフェイルオーバーを含む）、実際の Keycloak、CAS、OpenLDAP に対するシングルサインオンのテスト（[`deploy/sso-dev`](deploy/sso-dev)）、Java SDK（Java 17 + Spring Boot 3.5、Java 21 + Spring Boot 4.2）、Python SDK（3.10、3.13）、Node.js SDK（20、22）です。SDK の結合テストは、リポジトリのコードからビルドした実際のサーバーに接続します。

| 領域 | 対象 |
| --- | --- |
| core | 公開と取得、Schema による阻止、機密値の暗号化 / マスク / 認証、任意バージョンへのロールバック、割合グレーの分布、承認フロー、権限とトークン、クラスターのフォールバック、比較と同期、検索、公開ネームスペースのマージとプッシュ、リリースウィンドウ、凍結、予約公開、グレー中の全体公開、マイグレーション、Webhook アウトボックスとクラッシュ時の引き継ぎ |
| httpapi | コンソールの一連の操作、SSE とロングポーリングのプッシュ、Webhook 署名と配信 ID、凍結時の 409 と緊急公開、予約公開の実行、パスワード変更 |
| クラスター | レプリカ間プッシュ、インスタンス一覧の共有、唯一のリーダーと引き継ぎ、予約公開が 1 回だけ実行されること、同時起動と同時公開、異なるマスターキーの拒否、3 プロセスのフェイルオーバー |
| sso | 設定の解析と `${VAR}`、グループからロールへの対応付け、クレーム、CAS 応答の解析。偽の認証基盤に対する OIDC / OAuth2 / CAS の一連のログイン（偽のコールバック、state の再利用、nonce の誤り、外部へのリダイレクト）。OpenLDAP での LDAP。`deploy/sso-dev` で実際の Keycloak、CAS、OpenLDAP に対する E2E |
| 鍵 | 1.1 データベースの取り込み、オンラインのローテーションとバックグラウンド再暗号化（中断と再開、同時実行は 1 つ、別レプリカでの新しいキーの読み込み）、破棄の拒否条件、マスターキーの移行、リカバリーキー。CI で実際の Vault と LocalStack を使い Vault Transit / KV と AWS KMS をテスト |
| formats | properties の往復変換、各形式の検証、差分、JSON / YAML / text のマージ |
| SDK | Go、Java（27 件）、Python（28 件）、Node.js（30 件）：グレープッシュ、機密設定とトークン、ロングポーリング、認証、サーバー停止中のキャッシュ起動と再接続、プッシュ遅延 |
| web | パスのエスケープ、グレールールとリリースウィンドウの表示文言、時刻の書式、エラーオブジェクト |

## ディレクトリ構成

```
dbollo/
├── server/                    # Go サーバー（モジュール github.com/Chenfyuan/dbollo/server）
│   ├── cmd/dbollo/            # エントリーポイント
│   ├── internal/core/         # ドメイン：公開、グレー、承認、公開ネームスペース、リリース管理、権限、監査、Webhook
│   ├── internal/formats/      # 各形式のパース、JSON Schema 検証、差分、マージ
│   ├── internal/push/         # プロセス内プッシュハブ（レプリカ間は core のイベントテーブルで中継）
│   ├── internal/secure/       # 暗号化、セッション、トークン
│   ├── internal/httpapi/      # HTTP API とメトリクス
│   ├── internal/apolloimport/ # dbollo import-apollo：Apollo からのインポート
│   ├── internal/mcpserver/    # dbollo mcp：AI アシスタント向けの読み取り専用 MCP サーバー
│   ├── internal/webui/        # 内蔵するコンソールのビルド成果物
│   └── sdk/dbollo/            # Go SDK
├── sdk/java/                  # Java SDK と Spring Boot Starter（Maven）
├── sdk/python/                # Python SDK（同期 + asyncio）
├── sdk/node/                  # Node.js SDK（TypeScript、ESM + CommonJS）
├── web/                       # React + TypeScript コンソール（shadcn/ui + Tailwind）
├── deploy/                    # docker-compose と Kubernetes の複数レプリカ構成例、Apollo インポートの実環境テスト
├── docs/                      # 設計ドキュメントとスクリーンショット
├── scripts/dist.sh            # 複数プラットフォーム向けアーカイブのビルド
├── Dockerfile
└── Makefile
```

## よくある質問

<details>
<summary><b>Apollo のクライアントで Dbollo に接続できますか？</b></summary>

できません。Dbollo のロングポーリングは Apollo の考え方を踏襲していますが、パスとパラメーターが異なります。Dbollo の SDK を使うか、HTTP API を直接呼んでください。設定は `dbollo import-apollo` で一度にインポートできます。[Apollo からの移行](#apollo-からの移行)を参照してください。
</details>

<details>
<summary><b>SQLite のシングルノードを本番で使えますか？</b></summary>

設定サーバーがしばらく止まっても許容できる環境なら使えます。SQLite モードには高可用性がなく、サーバー停止中は公開できませんが、動作中のアプリには影響せず、新しく起動するアプリは SDK のローカルキャッシュから起動します。高可用性が必要なら `DBOLLO_DB` に MySQL か PostgreSQL を指定し、複数レプリカで動かしてください。
</details>

<details>
<summary><b>Dbollo が落ちたら業務アプリはどうなりますか？</b></summary>

動作中のアプリはメモリ上の設定を使い続け、新しく起動するアプリはローカルキャッシュ（`CacheDir` / `cache_dir`）から前回の設定を読みます。SDK は自動で再接続し、復旧後に停止中の変更を取り込みます。Spring Boot Starter はサーバーとキャッシュのどちらからも設定を得られない場合、デフォルトで起動を止めます。`fail-fast: false` で無効にできます。
</details>

<details>
<summary><b>マスターキーをなくしたらどうなりますか？</b></summary>

オフラインのリカバリーキー（`-recovery-public-key`）があれば、リカバリー用の秘密鍵と `dbollo keys rewrap` で新しいマスターキーにすべて復旧できます（[鍵管理](docs/KEYS.en.md#backup-and-recovery)）。ない場合、暗号化された機密設定は復号できなくなり、入力し直すしかありません。マスターキーはデータベースのバックアップとは別の場所で安全に保管するか、Vault / AWS KMS に置いてください。
</details>

<details>
<summary><b>なぜ WebSocket や gRPC ではなく SSE なのですか？</b></summary>

SSE は普通の HTTP レスポンスなので、多くのプロキシやゲートウェイを通過でき、curl でデバッグでき、再接続の仕組みも備えています。注意点はリバースプロキシのバッファリングを無効にすることだけです。SSE が通らない環境では、Java、Python、Node.js の SDK はロングポーリングに自動で切り替わります。Go SDK は SSE のみを使い、切断時は自動で再接続します。
</details>

<details>
<summary><b>1 インスタンスでどれくらいのクライアントを扱えますか？</b></summary>

Dbollo を 2 CPU コアに制限した状態で、同時購読 10,000 接続のプッシュ p99 は 83–113 ms、メモリは約 0.4 GB、SQLite で 15,000 接続の p99 は 131 ms でした（[ベンチマークレポート](docs/BENCHMARK.en.md)）。取得はメモリキャッシュから返し（エンコード済みのレスポンスをリリースごとにキャッシュ）、CPU 1 コアあたり毎秒約 50,000〜60,000 回です。接続がさらに多い場合は複数レプリカで分散できます。
</details>

<details>
<summary><b>複数レプリカで書き込みは競合しませんか？</b></summary>

しません。書き込みトランザクションはデータベース内で直列に実行されるため、バージョン番号が重複することはありません。公開は頻度の低い操作で、テストでは 4 つのレプリカが同時に 40 回の編集と公開を行っても結果は完全で一貫していました。
</details>

<details>
<summary><b>シングルサインオンに対応していますか？</b></summary>

対応しています。OIDC / OAuth 2.0（Keycloak、Okta、Azure AD など）、CAS、LDAP / Active Directory を同時に複数設定できます。初回ログイン時にアカウントを自動作成し、グループを管理者とアプリのロールに対応付けます。Dbollo 自身のパスワードログインは管理者だけに制限できます。会社固有のアドレスや秘密情報は、自分で書く YAML ファイルに入れます。[シングルサインオンのガイド](docs/SSO.en.md)（英語）を参照してください。
</details>

## 現状とロードマップ

Dbollo は新しいプロジェクトです。1.0.0 は 2026-12-18 にリリースし、その後の変更は [CHANGELOG](CHANGELOG.md)（中国語）の「未リリース」にまとめています。現状は次のとおりです。

- サーバー、コンソール、4 つの SDK に自動テストがあり、CI は SQLite、MySQL、PostgreSQL のすべてで成功しています。
- 3 レプリカの docker-compose 構成例は最後まで動作を確認済みです（PostgreSQL + 3 レプリカ + Nginx で、1 つのレプリカでの公開が別のレプリカの SSE 購読者に届いた）。
- リポジトリの Dockerfile と 3 レプリカの Kubernetes マニフェストはシングルノードの k3s で実測済みです（[デプロイ実測レポート](docs/DEPLOY-TEST.en.md)）。複数ノード、Ingress、クラウドのロードバランサーは実際のクラスターでまだ検証していません。
- 1.0 以降に追加したコンソール画面（公開ネームスペース、リリース管理、アカウント設定、Webhook 配信記録）は、型チェック、単体テスト、ビルド、API のスモークテストは通っていますが、ブラウザで 1 画面ずつ目視確認はしていません。
- 1.2.0 以降、Docker イメージはタグで動く Publish ワークフローが ghcr.io に公開します。同じワークフローが Java、Python、Node.js の SDK を Maven Central、PyPI、npm にも公開しますが、公開用アカウントの設定が済むまでは各 SDK の README に従ってソースからインストールしてください。

既知の制限：

- SQLite モードには高可用性がなく、サーバーの短時間の停止はクライアント側のキャッシュでしのぎます。
- 複数レプリカモードでは書き込みが直列に実行されます。データベース自体の高可用性は MySQL / PostgreSQL のレプリケーションやマネージドサービスに依存します。
- 複数レプリカモードでは、他レプリカの変更は最大でイベントポーリング 1 回分（デフォルト 100 ms）遅れてプッシュされます。レプリカが強制終了されると、そこに接続していたクライアントは SDK の再接続（初回は約 1 秒）を待つことになります。接続が切れないままレプリカがフリーズした場合、SDK はストリームが 70 秒無音になってから別のレプリカに移ります。
- Webhook の配信は少なくとも 1 回なので、まれに重複することがあり、通知の到着順も保証されません。
- 公開ネームスペースを公開したとき、Webhook が発火するのは所有アプリだけで、関連付けたアプリには届きません（クライアントへのプッシュには影響しません）。
- JSON のマージ結果はキー順に並びます。上書きされた YAML ノードのコメントは保持されません。
- 予約公開は 1 秒ごとに確認するため、実行時刻の精度は約 1 秒です。サーバー停止中に予定時刻を迎えた公開は起動後に実行されます（ウィンドウと凍結の確認は行われます）。
- パスワードを変更すると、そのユーザーの他のログインはすべてのレプリカで即座に無効になります。アクセストークンには影響しないので、必要なら個別に失効させてください。

ロードマップ：

- [x] MySQL / PostgreSQL ストレージと複数レプリカ構成
- [x] 公開ネームスペースと関連付けによる上書き
- [x] Java SDK と Spring Boot 連携
- [x] Python、Node.js SDK
- [x] 予約公開、リリースウィンドウ、変更凍結
- [x] 信頼性の高い Webhook 配信と配信記録
- [x] コンソールでのパスワード変更
- [x] Apollo からの設定のインポート（`dbollo import-apollo`）
- [x] シングルサインオン：OIDC / OAuth2、CAS、LDAP（[ガイド](docs/SSO.en.md)）
- [x] AI アシスタント向けの読み取り専用 MCP サーバー（`dbollo mcp`）
- [x] アカウント管理（無効化、削除、リセット、ロック）と環境ごとの権限
- [x] Docker イメージの公開（ghcr.io）
- [x] アプリ・環境単位の設定のエクスポートとインポート（`dbollo export` / `dbollo import`、[ガイド](docs/BACKUP.en.md)）
- [ ] SDK の Maven Central、PyPI、npm への公開（ワークフローは準備済み、アカウント設定待ち）

1.4 のメトリクスゲートと 2.0 の AI 設定（詳細、順序、工数は[ロードマップ](docs/ROADMAP.en.md)、英語）：

- [x] 1.4 メトリクスゲート：グレーリリース中に Prometheus の指標やアラートで自動的に一時停止・取り消し（[説明](docs/GATES.en.md)、英語）
- [x] 1.4 段階的な自動ロールアウト：ステップごとにゲートを通過して拡大
- [ ] 2.0 AI 用ネームスペース形式 `prompt`、`model-route`、任意のバージョンラベル
- [ ] 2.0 SDK からの結果レポート、品質スコア・コスト・レイテンシ・エラー率によるグレーリリース
- [ ] 2.0 公開前の評価ゲート、結果を承認申請に記録
- [ ] 2.0 モデル API キーの期限通知、アプリ・環境ごとの呼び出し上限とコスト上限
- [ ] 2.0 値の出どころを説明する MCP ツール、下書きと申請だけができる `mcp:draft` トークン
- [ ] 2.0 キーごとの変更履歴、設定バージョンを OpenTelemetry / Langfuse のトレースに付与

## コントリビュート

Issue と Pull Request を歓迎します。開発環境、コード規約、手順は [CONTRIBUTING.md](CONTRIBUTING.md)（英語）を参照してください。提出前に `make test` を実行し、Go のコードは `gofmt` で整形してください。

## セキュリティ

セキュリティ上の問題は公開の Issue に書かず、[SECURITY.md](SECURITY.md) の方法で非公開で報告してください。

## ライセンスと謝辞

Dbollo は [Apache License 2.0](LICENSE) で公開しています。

Dbollo のモデルと多くの設計は [Apollo](https://github.com/apolloconfig/apollo) に着想を得ています。Apollo のチームとコミュニティの長年の取り組みに感謝します。

## Star History

<a href="https://www.star-history.com/#Chenfyuan/dbollo&Date">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=Chenfyuan/dbollo&type=Date&theme=dark" />
    <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=Chenfyuan/dbollo&type=Date" />
    <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=Chenfyuan/dbollo&type=Date" />
  </picture>
</a>
